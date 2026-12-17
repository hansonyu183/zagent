package collaboration_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/management/collabfixture"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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
	f := collabfixture.New(t, ctx, db)
	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, db, fn) }
	users := f.Users
	batch := func(agent, event string) collaboration.BatchRef { return f.Batch(agent, event, "") }
	ask := f.Ask
	decide := func(id, user, decision string) error {
		return commit(func(tx pgx.Tx) error { return collaboration.Decide(ctx, tx, id, users[user], decision) })
	}
	inspect := func(id, task, actor string, review bool, want collaboration.Request) collaboration.Request {
		t.Helper()
		var got collaboration.Request
		check(commit(func(tx pgx.Tx) error {
			var err error
			if review {
				got, err = collaboration.Review(ctx, tx, id, users[actor])
			} else {
				got, err = collaboration.Approved(ctx, tx, id, task, actor)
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
		return got
	}
	var none collaboration.Request
	for _, from := range []string{"alice", "buyer"} {
		for _, to := range []string{"bob", "audit"} {
			id, want := ask(from, batch(to, from))
			inspect(id, want.TaskID, to, false, none)
			inspect(id, want.TaskID, "alice", true, none)
			inspect(id, want.TaskID, "bob", true, want)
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
			inspect(id, want.TaskID, to, false, want)
			inspect(id, want.TaskID, from, false, none)
			t.Log(from, to, "one approval, original scope only")
		}
	}
	testWithdrawal(t, db, users["bob"], f.Scope, f.Run)
	id, want := ask("buyer", batch("audit", "cancel"))
	denied(commit(func(tx pgx.Tx) error { return collaboration.Cancel(ctx, tx, id, "alice") }))
	check(commit(func(tx pgx.Tx) error { return collaboration.Cancel(ctx, tx, id, "buyer") }))
	denied(decide(id, "bob", "approved"))
	inspect(id, want.TaskID, "audit", false, none)
	id, want = ask("buyer", batch("audit", "reject"))
	// Only the verifier result is synthetic. Actual OIT sessions and bindings
	// above are not proof of an employee action.
	apply := func(expected collaboration.Intent, evidence *collaboration.Intent) error {
		var verify func() (collaboration.Intent, error)
		if evidence != nil {
			verify = func() (collaboration.Intent, error) { return *evidence, nil }
		}
		return commit(func(tx pgx.Tx) error { return collaboration.ApplyIntent(ctx, tx, expected, verify) })
	}
	review := func(id, employee string, want collaboration.Request) collaboration.Intent {
		shown := inspect(id, want.TaskID, employee, true, want)
		return collaboration.Intent{Employee: users[employee], RequestID: id, Shown: shown, Action: "approved"}
	}
	choice := review(id, "bob", want)
	denied(apply(choice, nil))
	wrong := choice
	wrong.RequestID = want.TaskID
	denied(apply(choice, &wrong))
	wrong = choice
	wrong.Employee = users["alice"]
	denied(apply(choice, &wrong))
	wrong = choice
	wrong.Shown.Scope.Expected = "different"
	denied(apply(wrong, &wrong))
	reject := choice
	reject.Action = "rejected"
	denied(apply(reject, &choice))
	check(apply(reject, &reject))
	denied(apply(choice, &choice))
	inspect(id, want.TaskID, "audit", false, none)

	otherTask := want.TaskID
	// Only the isolated governance fixture changes owner. No transfer or grant.
	id, want = ask("buyer", batch("audit", "owner"))
	oldChoice := review(id, "bob", want)
	db.Reset() // Resolve pending ownership on fresh connections.
	_, err = db.Exec(ctx, "UPDATE gov_agents SET owner_id='alice' WHERE id='audit'")
	check(err)
	inspect(id, want.TaskID, "bob", true, none)
	denied(apply(oldChoice, &oldChoice))
	approved := review(id, "alice", want)
	check(apply(approved, &approved))
	denied(apply(approved, &approved))
	revoke := approved
	revoke.Action = "revoked"
	denied(apply(revoke, &approved))
	inspect(id, want.TaskID, "audit", false, want)
	inspect(id, otherTask, "audit", false, none)
	denied(commit(func(tx pgx.Tx) error { return collaboration.Revoke(ctx, tx, id, users["bob"]) }))
	check(apply(revoke, &revoke))
	denied(apply(revoke, &revoke))
	inspect(id, want.TaskID, "audit", false, none)
	denied(decide(id, "alice", "approved"))

	if os.Getenv("ZA51_VECTOR") != "" {
		key, sign := collabfixture.Signer(t)
		submit := func(i collaboration.Intent, proof string) error {
			return commit(func(tx pgx.Tx) error { return collaboration.ApplySignedIntent(ctx, tx, i, key, proof) })
		}
		id, want := ask("bob", batch("alice", "signed-reject"))
		reject := review(id, "alice", want)
		reject.Action = "rejected"
		check(submit(reject, sign(reject)))
		id, want = ask("bob", batch("audit", "signed-revoke"))
		original := review(id, "alice", want)
		display := func(actor string) (collaboration.Request, error) {
			var shown collaboration.Request
			err := commit(func(tx pgx.Tx) error {
				var e error
				shown, e = collaboration.ReviewRevocation(ctx, tx, id, users[actor])
				return e
			})
			return shown, err
		}
		_, err := display("alice")
		denied(err)
		proof := sign(original)
		changed := original
		changed.Shown.Responder = "alice"
		changedProof := sign(changed)
		denied(submit(original, changedProof)) // frozen display differs
		denied(submit(changed, changedProof))  // database differs
		check(submit(original, proof))
		denied(submit(original, proof))
		inspect(id, want.TaskID, "audit", false, want)
		// Restore the synthetic manager. This must not transfer revocation visibility.
		_, err = db.Exec(ctx, "UPDATE gov_agents SET owner_id='bob' WHERE id='audit'")
		check(err)
		if got, e := display("bob"); !errors.Is(e, governance.Forbidden) || got != (collaboration.Request{}) {
			t.Fatal("revocation display disclosed")
		}
		shown, err := display("alice")
		check(err)
		if shown != want {
			t.Fatal("wrong revocation display")
		}
		revoke := collaboration.Intent{Employee: users["alice"], RequestID: id, Action: "revoked", Shown: shown}
		denied(submit(revoke, proof))
		check(submit(revoke, sign(revoke)))
		_, err = display("alice")
		denied(err)
		inspect(id, want.TaskID, "audit", false, none)
		t.Log("oit-go #263 signed rejection, approval and fresh revocation")
	}
	// Two actual batches of the same plan have separate approvals.
	ref := batch("bob", "first")
	id, want = ask("buyer", ref)
	secondRef := batch("bob", "second")
	second, next := ask("buyer", secondRef)
	if next.TaskID == want.TaskID || second == id {
		t.Fatal("collapsed occurrences")
	}
	denied(commit(func(tx pgx.Tx) error {
		_, e := collaboration.Ask(ctx, tx, "buyer", "audit", want.TaskID, want.Scope)
		return e
	}))
	denied(commit(func(tx pgx.Tx) error {
		_, e := collaboration.RegisterTask(ctx, tx, collaboration.BatchRef{Agent: "audit", Plan: "review", Occurrence: "first"})
		return e
	}))
	check(commit(func(tx pgx.Tx) error {
		task, e := collaboration.LockTask(ctx, tx, ref)
		if e != nil {
			return e
		}
		// Another connection cannot acquire a write lock until admission ends.
		_, e = db.Exec(ctx, "SELECT id FROM collaboration_tasks WHERE id=$1 FOR UPDATE NOWAIT", task.ID)
		var conflict *pgconn.PgError
		if !errors.As(e, &conflict) || conflict.Code != "55P03" {
			t.Fatalf("missing admission lock: %v", e)
		}
		return nil
	}))
	denied(commit(func(tx pgx.Tx) error { return collaboration.PauseTask(ctx, tx, want.TaskID, "alice") }))
	check(commit(func(tx pgx.Tx) error { return collaboration.PauseTask(ctx, tx, want.TaskID, "bob") }))
	db.Reset()
	check(commit(func(tx pgx.Tx) error {
		task, e := collaboration.RegisterTask(ctx, tx, ref)
		if e != nil {
			return e
		}
		if task.ID != want.TaskID || !task.Paused || task.Owner != "bob" {
			t.Fatal("retry changed paused ownership")
		}
		return nil
	}))
	inspect(id, want.TaskID, "bob", true, want)
	inspect(second, next.TaskID, "bob", true, next)
	check(decide(id, "bob", "approved"))
	inspect(id, want.TaskID, "bob", false, none)
	inspect(second, next.TaskID, "bob", false, none)
	check(pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		paused, e := collaboration.CurrentTask(ctx, tx, ref)
		if e != nil {
			return e
		}
		if paused.ID != want.TaskID || !paused.Paused {
			t.Fatal("read-only check missed hold")
		}
		sibling, e := collaboration.CurrentTask(ctx, tx, secondRef)
		if e != nil {
			return e
		}
		if sibling.ID != next.TaskID || sibling.Paused || sibling.Owner != "bob" {
			t.Fatal("pause affected another occurrence")
		}
		return nil
	}))

	id, want = ask("bob", batch("alice", "unbind"))
	inspect(id, want.TaskID, "alice", true, want)
	check(f.Identities.Stop(ctx, oit.Binding{Agent: "alice", Identity: users["alice"]}, oit.Unbound))
	denied(decide(id, "alice", "approved"))
	inspect(id, want.TaskID, "alice", true, none)
	inspect(id, want.TaskID, "alice", false, none)
}
