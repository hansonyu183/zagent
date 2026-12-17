package management

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Two separate invocations against one disposable cluster allow a real
// PostgreSQL restart between recording the requests and processing them.
func TestOperationConfirmation(t *testing.T) {
	phase := os.Getenv("ZA46_CONFIRM")
	if phase == "" {
		t.Skip("see docs/oit-entry.md")
	}
	if os.Getenv("PGHOST") != "127.0.0.1" || os.Getenv("PGDATABASE") != "za46decision" || os.Getenv("PGPORT") == "" {
		t.Fatal("use the isolated decision database")
	}
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, "")
	check(err)
	defer db.Close()
	check(Register(http.NewServeMux(), db, ""))
	sql := func(q string) { t.Helper(); _, err := db.Exec(ctx, q); check(err) }
	actor := oit.Identity{Ledger: "trial", Operator: "worker"}
	sum := func(s string) [32]byte { return sha256.Sum256([]byte(s)) }
	original := OperationEvidence{Binding: oit.Binding{Agent: "alice", Identity: actor}, Operation: "operation:files:send", Target: sum("target"), Parameters: sum("args"), Baseline: sum("revision-1")}
	current := original
	// Synthetic evidence only. No employee session or source write.
	live, stop := context.WithCancel(ctx)
	defer stop()
	store := Confirmations{DB: db, Ready: live.Err,
		Current: func(context.Context, string) (OperationEvidence, error) { return current, nil },
		verify: func(_ context.Context, id, proof string) (oit.Identity, string, error) {
			switch proof {
			case id + "/yes":
				return actor, "approved", nil
			case id + "/no":
				return actor, "rejected", nil
			case id + "/unclear":
				return actor, "resume", nil
			case id + "/other":
				return oit.Identity{Ledger: "trial", Operator: "other"}, "approved", nil
			case id + "/peer":
				return oit.Identity{Ledger: "peer", Operator: "worker"}, "approved", nil
			default:
				return oit.Identity{}, "", governance.Forbidden
			}
		},
	}
	if phase == "prepare" {
		sql(`INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES('alice','test','trial','worker',true);
INSERT INTO oit_agents VALUES('alice','user');
INSERT INTO oit_bindings(agent,ledger,operator,is_primary,state) VALUES('alice','trial','worker',true,'active'),('alice','peer','worker',false,'active');
INSERT INTO gov_templates VALUES('trial','{"tool:files":"allow","operation:files:send":"confirm","operation:files:share":"confirm"}');
INSERT INTO gov_assignments VALUES('agent:alice','trial');`)
		waiting, err := store.Wait(ctx, "request-1")
		check(err)
		t.Log("waiting", waiting)
		return
	}
	if phase != "verify" {
		t.Fatal("use prepare or verify")
	}
	var id string
	check(db.QueryRow(ctx, `SELECT id::text FROM management_confirmations WHERE request_key='request-1' AND state='waiting'`).Scan(&id))
	r, err := store.Wait(ctx, "request-1")
	check(err)
	if r.ID != id || r.State != "waiting" {
		t.Fatal("lost pending request")
	}
	denied := func(err error) {
		t.Helper()
		if !errors.Is(err, governance.Forbidden) && !errors.Is(err, governance.Conflict) {
			t.Fatal("expected refusal", err)
		}
	}
	// Two concurrent requests must produce one committed transition.
	once := func(action func() error) {
		t.Helper()
		result := make(chan error, 2)
		start := make(chan struct{})
		for range 2 {
			go func() { <-start; result <- action() }()
		}
		close(start)
		a, b := <-result, <-result
		if a == nil {
			a, b = b, a
		}
		if !errors.Is(a, governance.Conflict) || b != nil {
			t.Fatalf("expected success and conflict, got %v and %v", a, b)
		}
	}
	consume := func() error { return store.Consume(ctx, id, "request-1") }
	approve := func() error { return store.decide(ctx, id, id+"/yes") }
	current.Operation = "operation:files:list"
	_, err = store.Wait(ctx, "allowed")
	denied(err)
	current = original
	denied(consume())
	for _, proof := range []string{"", "worker", "replyTo", id + "/unclear", id + "/other", id + "/peer"} {
		denied(store.decide(ctx, id, proof))
	}
	missing := store
	missing.verify = nil
	denied(missing.decide(ctx, id, id+"/yes"))
	current.Baseline = sum("changed-before-decision")
	denied(approve())
	current = original
	once(approve)
	denied(store.decide(ctx, id, id+"/no"))
	denied(store.Consume(ctx, id, "request-2"))
	missing.Current = nil
	denied(missing.Consume(ctx, id, "request-1"))
	blocked := store
	blocked.Current = func(context.Context, string) (OperationEvidence, error) { return original, governance.Forbidden }
	denied(blocked.Consume(ctx, id, "request-1"))
	for _, change := range []func(*OperationEvidence){
		func(e *OperationEvidence) { e.Binding.Ledger = "peer" },
		func(e *OperationEvidence) { e.Operation = "operation:files:share" },
		func(e *OperationEvidence) { e.Target = sum("other") },
		func(e *OperationEvidence) { e.Parameters = sum("changed") },
		func(e *OperationEvidence) { e.Baseline = sum("revision-2") },
		func(e *OperationEvidence) { e.Baseline = [32]byte{} },
	} {
		change(&current)
		_, err = store.Wait(ctx, "request-1")
		denied(err)
		denied(consume())
		current = original
	}
	once(consume)
	denied(consume())
	r, err = store.Wait(ctx, "request-1")
	check(err)
	if r.ID != id || r.State != "consumed" {
		t.Fatal("consumed request reopened")
	}

	refused, err := store.Wait(ctx, "request-2")
	check(err)
	denied(store.decide(ctx, refused.ID, id+"/yes"))
	check(store.decide(ctx, refused.ID, refused.ID+"/no"))
	denied(store.decide(ctx, refused.ID, refused.ID+"/yes"))
	denied(store.Consume(ctx, refused.ID, "request-2"))

	revoked, err := store.Wait(ctx, "request-3")
	check(err)
	check(store.decide(ctx, revoked.ID, revoked.ID+"/yes"))
	sql(`UPDATE gov_agents SET enabled=false WHERE id='alice'`)
	denied(store.Consume(ctx, revoked.ID, "request-3"))
	sql(`UPDATE gov_agents SET enabled=true WHERE id='alice'`)
	sql(`UPDATE gov_templates SET rules='{"tool:files":"deny"}' WHERE name='trial'`)
	denied(store.Consume(ctx, revoked.ID, "request-3"))
	_, err = store.Wait(ctx, "denied")
	denied(err)
	check(db.QueryRow(ctx, `SELECT 1 FROM management_confirmations WHERE id=$1 AND state='approved' AND consumed_at IS NULL`, revoked.ID).Scan(nil))
}
