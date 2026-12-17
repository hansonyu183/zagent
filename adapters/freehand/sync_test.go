package freehand_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Run only with tests.freehand.history_sync and a disposable cluster.
func TestHistorySync(t *testing.T) {
	if os.Getenv("ZA44_SYNC") != "1" {
		t.Skip("requires disposable databases and Freehand 0.1.5")
	}
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	platform, err := pgxpool.New(ctx, "")
	check(err)
	defer platform.Close()
	db, err := pgxpool.New(ctx, "dbname=inbox")
	check(err)
	defer db.Close()
	_, err = platform.Exec(ctx, governance.Schema+scheduler.Schema+`
 INSERT INTO gov_agents(id,department,enabled) VALUES('a','sales',true);
 INSERT INTO gov_templates VALUES ('work','{"tool:scheduler":"allow"}');
 INSERT INTO gov_assignments VALUES ('agent:a','work');`)
	check(err)
	_, err = db.Exec(ctx, freehand.Schema+freehand.HistorySchema)
	check(err)
	queue := scheduler.Queue{DB: platform}
	run := func(q scheduler.Request) any {
		t.Helper()
		raw, err := json.Marshal(q)
		check(err)
		r := queue.Handle(ctx, "a", true, raw)
		if r.Code != 200 {
			t.Fatal(q.Action, r.Code)
		}
		return r.Data
	}
	at := time.Now().Add(-3 * time.Minute)
	run(scheduler.Request{Action: "plan", Plan: "history", Task: "sync", Period: 60, At: &at})
	run(scheduler.Request{Action: "tick"})
	claim := func() scheduler.Batch { return run(scheduler.Request{Action: "claim"}).(scheduler.Batch) }
	owner := freehand.Scope{Ledger: "trial", Operator: "worker", Agent: "a"}
	home := t.TempDir()
	folder := filepath.Join(home, "sessions", "native")
	write := func(path, s string) {
		t.Helper()
		file := filepath.Join(folder, path)
		check(os.MkdirAll(filepath.Dir(file), 0700))
		check(os.WriteFile(file, []byte(s), 0600))
	}
	write("session.json", `{"id":"native","title":"synthetic"}`)
	write("task.md", "alpha")
	journal := `{"kind":"model_call","input_tokens":5,"output_tokens":2}
{"kind":"assistant","text":"blue"}
`
	add := func(n int, mid, text string) {
		_, err := db.Exec(ctx, `INSERT INTO freehand_messages(ledger,operator_id,message_id,agent,conversation,fingerprint,native_session,turn,reply)
 VALUES('trial','worker',$1,'a','conv','x','native',$2,$3)`, mid, n, text)
		check(err)
		meta, err := json.Marshal(map[string]any{"turn": n, "status": "done"})
		check(err)
		write(".state/meta.json", string(meta))
		write("log/journal.jsonl", journal)
	}
	add(1, "one", "blue")
	calls := 0
	revoked := false
	x := freehand.HistoryIndex{Inbox: freehand.Inbox{
		DB: db, Current: func(context.Context, string, string, string) (freehand.Scope, error) { return owner, nil },
		Command: func(ctx context.Context, agent string) *exec.Cmd {
			calls++
			c := exec.CommandContext(ctx, "python3", "-B", "-c", `import runpy; runpy.run_path("runtime.py")["run"]()`)
			c.Env = append(os.Environ(), "FREEHAND_HOME="+home)
			return c
		},
	}, Permit: func(_ context.Context, _ freehand.Scope, h freehand.HistoryHit) ([32]byte, [32]byte, error) {
		if h.MessageID == "one" {
			if revoked {
				return [32]byte{}, [32]byte{}, errors.New("revoked")
			}
			return sha256.Sum256([]byte("alpha")), sha256.Sum256([]byte("blue")), nil
		}
		return sha256.Sum256([]byte("beta")), sha256.Sum256([]byte("green")), nil
	}}
	sync := func(b scheduler.Batch) error { return x.RunBatch(ctx, queue, owner, b.ID, b.Attempt) }
	b := claim()
	check(sync(b))
	if sync(b) == nil {
		t.Fatal("replayed completed batch")
	}
	check(sync(claim()))
	if calls != 1 {
		t.Fatal("unchanged session re-exported")
	}
	journal += `{"kind":"user","text":"beta"}
{"kind":"model_call","input_tokens":9,"output_tokens":3}
{"kind":"assistant","text":"green"}
`
	add(2, "two", "green")
	check(sync(claim()))
	search := func(query, id string) {
		t.Helper()
		hits, err := x.Search(ctx, owner, query)
		check(err)
		if id == "" && len(hits) == 0 {
			return
		}
		if len(hits) != 1 || hits[0].MessageID != id {
			t.Fatal(query, hits)
		}
	}
	search("alpha", "one")
	search("green", "two")
	journal += `{"kind":"user","text":"synthetic-canary"}
{"kind":"model_call","input_tokens":9,"output_tokens":3}
{"kind":"assistant","text":"green"}
`
	add(3, "three", "green")
	if sync(claim()) == nil || calls != 3 {
		t.Fatal("unapproved turn")
	}
	revoked = true
	search("blue", "")
	search("beta", "two")
}
