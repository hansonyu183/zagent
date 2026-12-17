package collaboration_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { oittest.Run(m) }

func TestCollaboration(t *testing.T) {
	name := os.Getenv("ZA39_DATABASE")
	if name == "" {
		t.Skip("run tests/management/collaboration.sh")
	}
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	denied := func(err error) {
		t.Helper()
		if !errors.Is(err, governance.Forbidden) {
			t.Fatalf("expected denial, got %v", err)
		}
	}
	db, err := pgxpool.New(ctx, "dbname="+name)
	check(err)
	defer db.Close()
	_, err = db.Exec(ctx, governance.Schema+collaboration.Schema)
	check(err)
	identities, err := oit.New(ctx, db, oittest.Server, nil, nil)
	check(err)
	directory := governance.Directory{Identities: identities}
	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, db, fn) }
	users := map[string]oit.Identity{}
	for _, a := range []governance.Agent{
		{ID: "alice", Kind: oit.User, Department: "buy", Ledger: "trial", Operator: "worker"},
		{ID: "bob", Kind: oit.User, Ledger: "trial", Operator: "manager"},
		{ID: "buyer", Kind: oit.Dedicated, Owner: "alice", Department: "buy"},
		{ID: "audit", Kind: oit.Dedicated, Owner: "bob", Department: "finance"},
	} {
		check(commit(func(tx pgx.Tx) error { _, e := directory.Create(ctx, tx, a); return e }))
		if a.Kind == oit.User {
			c := oittest.LoginAs(t, a.Ledger, a.Operator)
			users[a.ID] = oit.Identity{Ledger: a.Ledger, Operator: a.Operator}
			check(identities.Connect(ctx, oit.Binding{Agent: a.ID, Identity: users[a.ID]}, c.Token))
		}
		enabled := true
		check(commit(func(tx pgx.Tx) error {
			_, e := directory.Activate(ctx, tx, governance.Activation{Agent: a.ID, Enabled: &enabled})
			return e
		}))
	}
	scope := collaboration.Scope{Task: "purchase-1", Origin: "采购自办", Purpose: "核款", Work: "核对付款状态", Data: "指定采购单", Operation: "只读", Expected: "是否已付"}
	ask := func(from, to string) string {
		var id string
		check(commit(func(tx pgx.Tx) error {
			var err error
			id, err = collaboration.Ask(ctx, tx, from, to, scope)
			return err
		}))
		return id
	}
	decide := func(id, user, decision string) error {
		return commit(func(tx pgx.Tx) error { return collaboration.Decide(ctx, tx, id, users[user], decision) })
	}
	inspect := func(id, actor string, review bool, want collaboration.Request) {
		t.Helper()
		check(commit(func(tx pgx.Tx) error {
			var got collaboration.Request
			var err error
			if review {
				got, err = collaboration.Review(ctx, tx, id, users[actor])
			} else {
				got, err = collaboration.Approved(ctx, tx, id, scope.Task, actor)
			}
			if want.Requester == "" {
				denied(err)
			} else {
				check(err)
			}
			if got != want {
				t.Fatal("incorrect disclosure scope")
			}
			return nil
		}))
	}
	var none collaboration.Request
	for _, from := range []string{"alice", "buyer"} {
		for _, to := range []string{"bob", "audit"} {
			id := ask(from, to)
			want := collaboration.Request{Requester: from, Responder: to, Department: "buy", Scope: scope}
			inspect(id, to, false, none)
			inspect(id, "alice", true, none)
			inspect(id, "bob", true, want)
			denied(decide(id, "alice", "approved"))
			results := make(chan error, 2)
			for range 2 {
				go func() { results <- decide(id, "bob", "approved") }()
			}
			first, second := <-results, <-results
			if first != nil {
				first, second = second, first
			}
			check(first)
			denied(second)
			denied(decide(id, "bob", "rejected"))
			inspect(id, to, false, want)
			inspect(id, from, false, none)
			t.Log(from, to, "one approval, original scope only")
		}
	}
	id := ask("buyer", "audit")
	denied(commit(func(tx pgx.Tx) error { return collaboration.Cancel(ctx, tx, id, "alice") }))
	check(commit(func(tx pgx.Tx) error { return collaboration.Cancel(ctx, tx, id, "buyer") }))
	denied(decide(id, "bob", "approved"))
	inspect(id, "audit", false, none)
	id = ask("buyer", "audit")
	check(decide(id, "bob", "rejected"))
	denied(decide(id, "bob", "approved"))
	inspect(id, "audit", false, none)

	// Only the isolated governance fixture changes owner. No transfer or grant.
	id = ask("buyer", "audit")
	db.Reset() // Resolve pending ownership on fresh connections.
	_, err = db.Exec(ctx, "UPDATE gov_agents SET owner_id='alice' WHERE id='audit'")
	check(err)
	inspect(id, "bob", true, none)
	denied(decide(id, "bob", "approved"))
	inspect(id, "alice", true, collaboration.Request{Requester: "buyer", Responder: "audit", Department: "buy", Scope: scope})
	check(decide(id, "alice", "approved"))
	denied(commit(func(tx pgx.Tx) error {
		_, err := collaboration.Approved(ctx, tx, id, "other-task", "audit")
		return err
	}))
	denied(commit(func(tx pgx.Tx) error { return collaboration.Revoke(ctx, tx, id, users["bob"]) }))
	check(commit(func(tx pgx.Tx) error { return collaboration.Revoke(ctx, tx, id, users["alice"]) }))
	inspect(id, "audit", false, none)
	denied(decide(id, "alice", "approved"))

	id = ask("bob", "alice")
	inspect(id, "alice", true, collaboration.Request{Requester: "bob", Responder: "alice", Scope: scope})
	check(identities.Stop(ctx, oit.Binding{Agent: "alice", Identity: users["alice"]}, oit.Unbound))
	denied(decide(id, "alice", "approved"))
	inspect(id, "alice", true, none)
	inspect(id, "alice", false, none)
}
