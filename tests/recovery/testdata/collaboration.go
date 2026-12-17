package recovery

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/internal/toolkit"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestCollaborationRollback(t *testing.T) {
	ctx := context.Background()
	check, pool := recoveryFixture(t, ctx)
	name := os.Getenv("ZA39_DATABASE")
	src := pool(name)
	db := src // The fixture's transaction closures follow db when we switch to the restored database.
	var err error
	// INSERT COLLABORATION FIXTURE
	_, err = db.Exec(ctx, sandbox.Schema+toolkit.Schema+scheduler.Schema+schema)
	check(err)

	want := collaboration.Request{Requester: "buyer", Department: "buy", Responder: "bob", Scope: scope}
	pending := ask("buyer", "bob")
	approved := ask("buyer", "bob")
	changed := ask("buyer", "audit")
	audit := want
	audit.Responder = "audit"
	inspect(pending, "bob", true, want)
	inspect(changed, "bob", true, audit)
	check(decide(approved, "bob", "approved"))
	inspect(approved, "bob", false, want)

	dir := t.TempDir()
	t.Setenv("PGDATABASE", name)
	check((&Service{DB: src}).dump(ctx, dir))
	data, err := os.ReadFile(filepath.Join(dir, "platform.dump"))
	check(err)
	snapshot := fmt.Sprintf("%x", sha256.Sum256(data))

	check(decide(pending, "bob", "rejected"))
	revoke := func() error {
		return commit(func(tx pgx.Tx) error { return collaboration.Revoke(ctx, tx, approved, users["bob"]) })
	}
	check(revoke())
	inspect(approved, "bob", false, none)
	_, err = src.Exec(ctx, "UPDATE gov_agents SET owner_id='alice' WHERE id='audit'")
	check(err)
	inspect(changed, "bob", true, none)
	denied(decide(changed, "bob", "approved"))
	inspect(changed, "alice", true, audit)

	target := "za_restore_" + name
	check(restoreDatabase(ctx, snapshot, dir, target))
	t.Cleanup(func() { _, err := src.Exec(ctx, "DROP DATABASE "+pgx.Identifier{target}.Sanitize()); check(err) })
	db = pool(target)
	check(db.QueryRow(ctx, `SELECT 1 WHERE NOT EXISTS (SELECT FROM collaboration_requests)
 AND NOT EXISTS (SELECT FROM gov_agents WHERE enabled)
 AND NOT EXISTS (SELECT FROM oit_bindings)`).Scan(nil))

	identities, err = oit.New(ctx, db, oittest.Server, nil, nil)
	check(err)
	directory = governance.Directory{Identities: identities}
	activate := func(id string) error {
		enabled := true
		return commit(func(tx pgx.Tx) error {
			_, e := directory.Activate(ctx, tx, governance.Activation{Agent: id, Enabled: &enabled})
			return e
		})
	}
	for _, id := range []string{"alice", "bob", "buyer"} {
		check(Reconcile(ctx, target, name, snapshot, id, ""))
		if u, ok := users[id]; ok {
			check(commit(func(tx pgx.Tx) error {
				_, e := directory.Associate(ctx, tx, governance.Association{Agent: id, Ledger: u.Ledger, Operator: u.Operator})
				return e
			}))
			c := oittest.LoginAs(t, u.Ledger, u.Operator)
			check(identities.Connect(ctx, oit.Binding{Agent: id, Identity: u}, c.Token))
		}
		check(activate(id))
	}
	if Reconcile(ctx, target, name, snapshot, "audit", "") != Conflict {
		t.Fatal("former owner passed reconciliation")
	}
	var blocked *pgconn.PgError
	if err := activate("audit"); !errors.As(err, &blocked) || blocked.Code != "23503" || blocked.Message != "archive pending" {
		t.Fatalf("expected quarantine trigger, got %v", err)
	}
	fresh := ask("buyer", "bob")
	inspect(fresh, "bob", true, want)
	inspect(fresh, "bob", false, none)
	for _, id := range []string{pending, approved, changed} {
		inspect(id, "bob", true, none)
		denied(decide(id, "bob", "approved"))
	}
	inspect(approved, "bob", false, none)
	denied(revoke())
	check(src.QueryRow(ctx, `SELECT 1 WHERE (SELECT state FROM collaboration_requests WHERE id=$1)='rejected'
 AND (SELECT state FROM collaboration_requests WHERE id=$2)='revoked'
 AND (SELECT state FROM collaboration_requests WHERE id=$3)='pending'`, pending, approved, changed).Scan(nil))
	t.Log("original IDs refused after reactivation; changed owner quarantined; fresh request pending")
}
