package management

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestHistoryPerson(t *testing.T) {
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
	alice, bob := bind("alice", "worker"), bind("bob", "manager")

	// Only the current scope crosses into the query. Origin permissions apply even for an administrator.
	read := func(scope personScope, target, sid string, n int) []string {
		var hits []string
		check(db.QueryRow(ctx, `SELECT array_agg(body::text ORDER BY n)
            FROM readable WHERE agent=$1 AND sid=$2 AND ($3 OR agent=$4)
            AND (($5::int=0 AND words @@ plainto_tsquery('simple','sample')) OR n=$5)`,
			target, sid, scope.admin, scope.agent, n).Scan(&hits))
		return hits
	}
	// Independent comparison against the original synthetic rows, not the permission view.
	baseline := func(agent string) (string, []string) {
		var sid string
		var rows []string
		check(db.QueryRow(ctx, "SELECT sid,array_agg(body::text ORDER BY n) FROM turns WHERE agent=$1 GROUP BY sid", agent).Scan(&sid, &rows))
		return sid, rows
	}
	a, first := baseline("alice")
	b, second := baseline("bob")
	expect := func(token, target, sid string, n, code int, want ...string) {
		t.Helper()
		r := httptest.NewRequest("GET", "/?admin=true&agent="+target, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		scope, ok := s.person(w, r)
		if w.Code != code || ok != (code == 200) {
			t.Fatalf("scope status %d instead of %d", w.Code, code)
		}
		if !ok {
			return
		}
		if got := read(scope, target, sid, n); !slices.Equal(got, want) {
			t.Fatalf("unexpected history for target %s reference %d", target, n)
		}
	}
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
	_, err = db.Exec(ctx, "DELETE FROM permits WHERE agent='alice' AND source='A'")
	check(err)
	for _, token := range []string{alice, admin} {
		expect(token, "alice", a, 0, 200, first[1])
		expect(token, "alice", a, 1, 200)
		expect(token, "alice", a, 2, 200, first[1])
	}
	expect(bob, "bob", b, 1, 200, second[0])
	post("/governance/activate", admin, map[string]any{"agent": "alice", "enabled": false})
	expect(alice, "alice", a, 0, 403)
	expect(alice, "alice", a, 2, 403)
	expect(admin, "alice", a, 2, 200, first[1])
	t.Log("revoked source hidden independently, disabled owner denied with original session")
}
