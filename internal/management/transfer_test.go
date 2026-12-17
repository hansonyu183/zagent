package management

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/tests/management/collabfixture"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTaskTransfer(t *testing.T) {
	mode := os.Getenv("ZA57_MODE")
	if mode == "" || os.Getenv("ZA57_DATABASE") == "" {
		t.Skip("run tests/management/collaboration.sh transfer")
	}
	ctx := context.Background()
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	t.Setenv("ZA39_DATABASE", os.Getenv("ZA57_DATABASE"))
	var key [32]byte
	_, err := rand.Read(key[:])
	check(err)
	oittest.CallerKey = hex.EncodeToString(key[:])
	check(oittest.Start())
	defer oittest.Stop()
	db, err := pgxpool.New(ctx, "dbname="+os.Getenv("ZA57_DATABASE"))
	check(err)
	defer db.Close()
	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, db, fn) }
	f := collabfixture.New(t, ctx, db)
	_, err = db.Exec(ctx, schema)
	check(err)
	t.Setenv("OIT_URL", oittest.Server)
	t.Setenv("OIT_ADMIN", "")
	var secret [24]byte
	_, err = rand.Read(secret[:])
	check(err)
	s := &service{db: db, password: hex.EncodeToString(secret[:]), sessions: map[string]session{}}
	// No listeners. Use real management authorization and transaction/audit handlers.
	call := func(handler http.HandlerFunc, action, token string, input any, code int) []byte {
		t.Helper()
		body, e := json.Marshal(input)
		check(e)
		req := httptest.NewRequest("POST", "/"+action, bytes.NewReader(body))
		req.Pattern = "POST /" + action
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler(w, req)
		if w.Code != code {
			t.Fatalf("%s: got %d want %d", action, w.Code, code)
		}
		return w.Body.Bytes()
	}
	login := func(operator, ledger, password string) string {
		var out struct{ Token string }
		check(json.Unmarshal(call(s.login, "sessions", "", map[string]string{"operator": operator, "ledger": ledger, "password": password}, 200), &out))
		return out.Token
	}
	admin := login("admin", "", s.password)
	recipient := login("worker", "trial", "abc123")
	original := login("manager", "trial", "abc123")
	refs := []collaboration.BatchRef{f.Batch("bob", "first", ""), f.Batch("bob", "second", "existing-receipt")}
	var ids, tasks []string
	for _, ref := range refs {
		id, r := f.Ask("buyer", ref)
		ids = append(ids, id)
		tasks = append(tasks, r.TaskID)
	}
	q := collaboration.TransferSpec{From: "bob", To: "alice"}
	check(db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&q.ID))
	n := 0
	switch mode {
	case "files":
	case "selected":
		q.Tasks = tasks[:1]
		n = 1
	case "all":
		q.All = true
		n = 2
	default:
		t.Fatal(mode)
	}
	transfer := s.protected(command(s, collaboration.Transfer))
	call(transfer, "transfer", original, q, 403)
	call(transfer, "transfer", admin, q, 200) // discard receipt after commit
	db.Reset()
	var manifest collaboration.Manifest
	check(json.Unmarshal(call(transfer, "transfer", admin, q, 200), &manifest))
	if len(manifest.Tasks) != n || len(manifest.Pending) != n {
		t.Fatal("wrong manifest")
	}
	verify := func(i int, owner string, paused bool) {
		t.Helper()
		check(commit(func(tx pgx.Tx) error {
			task, e := collaboration.CurrentTask(ctx, tx, refs[i])
			if e != nil {
				return e
			}
			if task.ID != tasks[i] || task.Owner != owner || task.Paused != paused {
				t.Fatal("wrong task binding")
			}
			return nil
		}))
	}
	for i, id := range ids {
		owner, other := "bob", "alice"
		if i < n {
			owner, other = other, owner
			if !slices.Contains(manifest.Tasks, tasks[i]) || !slices.Contains(manifest.Pending, id) {
				t.Fatal("changed IDs")
			}
		}
		verify(i, owner, i < n)
		check(commit(func(tx pgx.Tx) error {
			if _, e := collaboration.Review(ctx, tx, id, f.Users[other]); !errors.Is(e, governance.Forbidden) {
				t.Fatal("wrong reviewer")
			}
			if e := collaboration.Decide(ctx, tx, id, f.Users[other], "approved"); !errors.Is(e, governance.Forbidden) {
				t.Fatal("wrong approver")
			}
			r, e := collaboration.Review(ctx, tx, id, f.Users[owner])
			if e != nil {
				return e
			}
			if r.TaskID != tasks[i] || r.Responder != owner {
				t.Fatal("approval mapping lost")
			}
			return nil
		}))
	}
	t.Log(mode, n, "pending requests moved, original IDs preserved")
	if n == 0 {
		return
	}
	accept := acceptance{Transfer: q.ID, Task: tasks[0]}
	call(s.confirmTransfer, "accept", original, accept, 403)
	check(commit(func(tx pgx.Tx) error { return collaboration.Decide(ctx, tx, ids[0], f.Users["alice"], "approved") }))
	verify(0, "alice", true)
	if q.All {
		call(s.confirmTransfer, "accept", recipient, acceptance{Transfer: q.ID, Task: tasks[1]}, 403)
		verify(1, "alice", true)
		check(commit(func(tx pgx.Tx) error {
			_, e := governance.SaveTemplate(ctx, tx, governance.Template{Name: "schedule", Rules: map[string]string{"tool:scheduler": "deny"}})
			return e
		}))
		call(s.confirmTransfer, "accept", recipient, accept, 403)
		verify(0, "alice", true)
		return
	}
	call(s.confirmTransfer, "accept", recipient, accept, 200)
	call(s.confirmTransfer, "accept", recipient, accept, 403)
	call(transfer, "transfer", admin, q, 200)
	verify(0, "alice", false)
}
