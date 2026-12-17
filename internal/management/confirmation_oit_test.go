package management

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/hansonyu183/zagent/tests/oit/abprobe"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { oittest.Run(m) }

func TestABConfirmation(t *testing.T) {
	name := os.Getenv("ZA39_DATABASE")
	if name == "" {
		t.Skip("run tests/oit/identity.sh confirmation")
	}
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, "dbname="+name)
	check(err)
	defer db.Close()
	check(Register(http.NewServeMux(), db, ""))
	const agent = "buyer"
	tool := abprobe.New(t, db, agent)
	_, err = db.Exec(ctx, `INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES('buyer','test','east','worker',true);
 INSERT INTO gov_templates VALUES('read','{"tool:oit":"allow","operation:oit:sup.v_ab.by-number":"confirm"}');
 INSERT INTO gov_assignments VALUES('agent:buyer','read')`)
	check(err)
	requests := map[string]string{"revoked": "east", "control": "west", "hidden": "west"}
	live, stop := context.WithCancel(ctx)
	defer stop()
	store := Confirmations{DB: db, Ready: live.Err, Current: func(ctx context.Context, key string) (OperationEvidence, error) {
		b := oit.Binding{Agent: agent, Identity: oit.Identity{Ledger: requests[key], Operator: "worker"}}
		number, projection, err := tool.Read(ctx, b)
		if err != nil {
			return OperationEvidence{}, err
		}
		// The number is the target and the only parameter. The projection is
		// evidence for this read only, never a version for a business write.
		return OperationEvidence{Binding: b, Operation: "operation:oit:sup.v_ab.by-number", Target: number, Parameters: number, Baseline: projection}, nil
	}}
	sign := testChoices(t)
	approve := func(key string) string {
		t.Helper()
		r, err := store.Wait(ctx, key)
		check(err)
		proof := sign(r.ID, oit.Identity{Ledger: requests[key], Operator: "worker"}, "approved")
		check(store.decide(ctx, r.ID, proof))
		return r.ID
	}
	revoked := approve("revoked")
	control := approve("control")
	hidden := approve("hidden")
	requests["pending"] = "east"
	pending, err := store.Wait(ctx, "pending")
	check(err)
	proof := sign(pending.ID, oit.Identity{Ledger: "east", Operator: "worker"}, "approved")
	tool.Restrict("east")
	if err := store.decide(ctx, pending.ID, proof); !errors.Is(err, oit.ErrDenied) {
		t.Fatal("decision after revocation", err)
	}
	if err := store.Consume(ctx, revoked, "revoked"); !errors.Is(err, oit.ErrDenied) {
		t.Fatal("role revocation", err)
	}
	check(store.Consume(ctx, control, "control"))
	tool.Restrict("west")
	if err := store.Consume(ctx, hidden, "hidden"); !errors.Is(err, oit.ErrUnavailable) {
		t.Fatal("creator visibility", err)
	}

	observer, err := pgx.Connect(ctx, "dbname="+name)
	check(err)
	defer observer.Close(ctx)
	check(observer.QueryRow(ctx, `SELECT 1 FROM management_confirmations WHERE id=$1 AND state='waiting' AND decided_at IS NULL AND consumed_at IS NULL`, pending.ID).Scan(nil))
	for key, id := range map[string]string{"revoked": revoked, "control": control, "hidden": hidden} {
		var state string
		var consumed bool
		check(observer.QueryRow(ctx, `SELECT c.state,c.consumed_at IS NOT NULL FROM management_confirmations c
 JOIN oit_bindings b ON b.agent='buyer' AND b.ledger=$3 AND b.operator='worker' AND b.state='active'
 WHERE c.request_key=$1 AND c.id=$2 AND c.decided_at IS NOT NULL`, key, id, requests[key]).Scan(&state, &consumed))
		if key == "control" && (state != "consumed" || !consumed) || key != "control" && (state != "approved" || consumed) {
			t.Fatal(key, state, consumed)
		}
		t.Logf("%s %.8s %s consumed=%t", key, id, state, consumed)
	}
}
