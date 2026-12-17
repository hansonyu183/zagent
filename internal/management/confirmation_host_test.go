package management_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/management"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Exercise only the trusted host surface. No decision, employee proof or live source.
func TestConfirmationHost(t *testing.T) {
	if os.Getenv("ZA46_HOST") != "1" {
		t.Skip("see docs/oit-entry.md")
	}
	if os.Getenv("PGHOST") != "127.0.0.1" || os.Getenv("PGDATABASE") != "za46host" || os.Getenv("PGPORT") == "" {
		t.Fatal("use the isolated host database")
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
	check(management.Register(http.NewServeMux(), db, ""))
	live, stop := context.WithCancel(ctx)
	defer stop()
	_, err = db.Exec(ctx, `INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES('buyer','test','east','worker',true);
 INSERT INTO oit_agents VALUES('buyer','user');
 INSERT INTO oit_bindings(agent,ledger,operator,is_primary,state) VALUES('buyer','east','worker',true,'active');
 INSERT INTO gov_templates VALUES('read','{"tool:oit":"confirm","operation:oit:sup.v_ab.by-number":"confirm"}');
 INSERT INTO gov_assignments VALUES('agent:buyer','read')`)
	check(err)
	const key = "host-1"
	number := sha256.Sum256([]byte("fixture"))
	evidence := management.OperationEvidence{
		Binding:   oit.Binding{Agent: "buyer", Identity: oit.Identity{Ledger: "east", Operator: "worker"}},
		Operation: "operation:oit:sup.v_ab.by-number", Target: number, Parameters: number, Baseline: sha256.Sum256([]byte("projection")),
	}
	host := management.Confirmations{DB: db, Current: func(_ context.Context, request string) (management.OperationEvidence, error) {
		if request != key {
			t.Fatalf("wrong execution key %q", request)
		}
		return evidence, nil
	}}
	record, err := host.Wait(ctx, key)
	check(err)
	if record.ID == "" || record.State != "waiting" {
		t.Fatal(record)
	}
	consume := func(want error) {
		t.Helper()
		if err := host.Consume(ctx, record.ID, key); !errors.Is(err, want) {
			t.Fatalf("consume: got %v, want %v", err, want)
		}
	}
	consume(governance.Forbidden)
	host.Ready = live.Err
	consume(governance.Conflict)
	stop()
	consume(context.Canceled)
	again, err := host.Wait(ctx, key)
	check(err)
	if again != record {
		t.Fatal("waiting receipt changed")
	}
	evidence.Baseline = sha256.Sum256([]byte("changed"))
	if r, err := host.Wait(ctx, key); !errors.Is(err, governance.Conflict) || r != (management.Confirmation{}) {
		t.Fatalf("changed evidence: %v %v", r, err)
	}
}
