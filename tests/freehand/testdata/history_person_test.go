package management

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestHistoryPerson(t *testing.T)     { historyAccess(t, false) }
func TestHistoryConcurrent(t *testing.T) { historyAccess(t, true) }

func historyAccess(t *testing.T, concurrent bool) {
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	if os.Getenv("ZA39_PORT") == "" || os.Getenv("PGHOST") == "" {
		t.Fatal("requires isolated history fixture")
	}
	t.Setenv("OIT_URL", oittest.Server)
	db, err := pgxpool.New(ctx, "")
	check(err)
	defer db.Close()
	_, err = db.Exec(ctx, schema)
	check(err)
	s := service{db: db, password: "synthetic"}
	mux := http.NewServeMux()
	check(s.register(mux))
	post := func(path, token string, body any) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		check(err)
		r := httptest.NewRequest("POST", path, bytes.NewReader(raw))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
		return w
	}
	login := func(ledger, operator, password string) string {
		w := post("/sessions", "", map[string]string{"ledger": ledger, "operator": operator, "password": password})
		var reply struct{ Token string }
		check(json.NewDecoder(w.Body).Decode(&reply))
		return reply.Token
	}
	admin := login("", "admin", s.password)
	identities, err := oit.New(ctx, db, oittest.Server, nil, nil)
	check(err)
	bind := func(agent, operator string) string {
		post("/governance/create", admin, map[string]string{"id": agent, "kind": "user", "ledger": "trial", "operator": operator})
		b := oit.Binding{Agent: agent, Identity: oit.Identity{Ledger: "trial", Operator: operator}}
		check(identities.Connect(ctx, b, oittest.LoginAs(t, "trial", operator).Token))
		post("/governance/activate", admin, map[string]any{"agent": agent, "enabled": true})
		return login("trial", operator, "abc123")
	}
	alice := bind("alice", "worker")

	// Only the current scope crosses into the query. Origin permissions apply even for an administrator.
	const query = `SELECT array_agg(body::text ORDER BY n) AS hits
            FROM readable WHERE agent=$1 AND sid=$2 AND ($3 OR agent=$4)
            AND (($5::int=0 AND words @@ plainto_tsquery('simple','sample')) OR n=$5)`
	read := func(scope personScope, target, sid string, n int, statement string) ([]string, error) {
		var hits []string
		err := db.QueryRow(ctx, statement, target, sid, scope.admin, scope.agent, n).Scan(&hits)
		return hits, err
	}
	// Independent comparison against the original synthetic rows, not the permission view.
	baseline := func(agent string) (string, []string) {
		var sid string
		var rows []string
		check(db.QueryRow(ctx, "SELECT sid,array_agg(body::text ORDER BY n) FROM turns WHERE agent=$1 GROUP BY sid", agent).Scan(&sid, &rows))
		return sid, rows
	}
	a, first := baseline("alice")
	resolve := func(token, target string, code int) (personScope, bool) {
		t.Helper()
		r := httptest.NewRequest("GET", "/?admin=true&agent="+target, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		scope, ok := s.person(w, r)
		if w.Code != code || ok != (code == 200) {
			t.Fatalf("scope status %d instead of %d", w.Code, code)
		}
		return scope, ok
	}
	expect := func(token, target, sid string, n, code int, want ...string) {
		t.Helper()
		scope, ok := resolve(token, target, code)
		if !ok {
			return
		}
		got, err := read(scope, target, sid, n, query)
		check(err)
		if !slices.Equal(got, want) {
			t.Fatalf("unexpected history for target %s reference %d", target, n)
		}
	}
	afterRevocation := func(token string) {
		t.Helper()
		expect(token, "alice", a, 0, 200, first[1])
		expect(token, "alice", a, 1, 200)
		expect(token, "alice", a, 2, 200, first[1])
	}
	const revoke = "DELETE FROM permits WHERE agent='alice' AND source='A'"
	if concurrent {
		tx, err := db.Begin(ctx)
		check(err)
		defer tx.Rollback(ctx)
		_, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(44)")
		check(err)
		_, err = tx.Exec(ctx, revoke)
		check(err)

		// Pause both statements after aggregation, before returning their rows.
		const paused = `SELECT hits FROM (SELECT hits, pg_advisory_xact_lock_shared(44) FROM (` + query + `) q) pending`
		type result struct {
			n    int
			hits []string
			err  error
		}
		done := make(chan result, 2)
		for _, n := range []int{0, 1} {
			scope, _ := resolve(alice, "alice", 200)
			go func() {
				hits, err := read(scope, "alice", a, n, paused)
				done <- result{n, hits, err}
			}()
		}
		deadline, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		for {
			var waiting int
			check(tx.QueryRow(deadline, `SELECT count(*) FROM pg_locks
                WHERE locktype='advisory' AND NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid))`).Scan(&waiting))
			if waiting == 2 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		// A third request has passed identity verification but has not yet queried content.
		pending, _ := resolve(alice, "alice", 200)
		check(tx.Commit(ctx))
		for range 2 {
			res := <-done
			check(res.err)
			want := first
			if res.n == 1 {
				want = first[:1]
			}
			if !slices.Equal(res.hits, want) {
				t.Fatalf("in-flight read %d differed from pre-commit snapshot", res.n)
			}
		}
		t.Log("both in-flight statements returned the old source after commit")
		hits, err := read(pending, "alice", a, 0, query)
		check(err)
		if !slices.Equal(hits, first[1:]) {
			t.Fatal("request authenticated before commit did not observe the new source permissions")
		}
		t.Log("pending request with first content query after commit returned B only")
		afterRevocation(alice)
		t.Log("fresh search and references exclude A and retain B")
		return
	}
	bob := bind("bob", "manager")
	b, second := baseline("bob")
	for _, token := range []string{alice, admin} {
		expect(token, "alice", a, 0, 200, first...)
		expect(token, "alice", a, 1, 200, first[0])
	}
	for _, token := range []string{bob, admin} {
		expect(token, "bob", b, 0, 200, second...)
		expect(token, "bob", b, 1, 200, second[0])
	}
	for _, n := range []int{0, 1} {
		expect(bob, "alice", a, n, 200)
		expect(alice, "bob", b, n, 200)
	}
	t.Log("owner and admin visible, cross-agent search and references empty")
	_, err = db.Exec(ctx, revoke)
	check(err)
	afterRevocation(alice)
	afterRevocation(admin)
	expect(bob, "bob", b, 1, 200, second[0])
	post("/governance/activate", admin, map[string]any{"agent": "alice", "enabled": false})
	expect(alice, "alice", a, 0, 403)
	expect(alice, "alice", a, 2, 403)
	expect(admin, "alice", a, 2, 200, first[1])
	t.Log("revoked source hidden independently, disabled owner denied with original session")
}
