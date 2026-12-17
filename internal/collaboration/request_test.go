package collaboration_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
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
	_, err = db.Exec(ctx, governance.Schema+scheduler.Schema+collaboration.Schema)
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
	queue := scheduler.Queue{DB: db}
	run := func(agent string, q scheduler.Request) any {
		t.Helper()
		raw, e := json.Marshal(q)
		check(e)
		r := queue.Handle(ctx, agent, q.Action == "signal", raw)
		if r.Code != 200 {
			t.Fatalf("%s: %d", q.Action, r.Code)
		}
		return r.Data
	}
	check(commit(func(tx pgx.Tx) error {
		_, e := governance.SaveTemplate(ctx, tx, governance.Template{Name: "schedule", Rules: map[string]string{"tool:scheduler": "allow"}})
		return e
	}))
	for _, agent := range []string{"bob", "audit", "alice"} {
		check(commit(func(tx pgx.Tx) error {
			_, e := governance.Assign(ctx, tx, governance.Assignment{Scope: "agent:" + agent, Template: "schedule"})
			return e
		}))
		run(agent, scheduler.Request{Action: "plan", Plan: "review", Task: "同一段任务说明", Kind: "event"})
	}
	batch := func(agent, event string) collaboration.BatchRef {
		t.Helper()
		run(agent, scheduler.Request{Action: "signal", Kind: "event", Plan: "review", Event: event})
		b := run(agent, scheduler.Request{Action: "claim"}).(scheduler.Batch)
		run(agent, scheduler.Request{Action: "wait", ID: b.ID, Attempt: b.Attempt})
		return collaboration.BatchRef{Agent: agent, Plan: b.Plan, Occurrence: event}
	}
	scope := collaboration.Scope{Origin: "采购自办", Purpose: "核款", Work: "核对付款状态", Data: "指定采购单", Operation: "只读", Expected: "是否已付"}
	ask := func(from string, ref collaboration.BatchRef) (string, collaboration.Request) {
		t.Helper()
		var id string
		want := collaboration.Request{Requester: from, Responder: ref.Agent, Department: "buy", Scope: scope}
		if from == "bob" {
			want.Department = ""
		}
		check(commit(func(tx pgx.Tx) error {
			task, e := collaboration.RegisterTask(ctx, tx, ref)
			if e != nil {
				return e
			}
			want.TaskID = task.ID
			id, e = collaboration.Ask(ctx, tx, from, ref.Agent, task.ID, scope)
			return e
		}))
		return id, want
	}
	if os.Getenv("ZA50_REPLIES") == "1" {
		key, sign := signer(t)
		// Independent OIT sessions exercise the host boundary, not a WeChat login.
		host := func(agent, channel string) collaboration.ReplyHost {
			user := users[agent]
			login := oittest.LoginAs(t, user.Ledger, user.Operator)
			return collaboration.ReplyHost{Key: key, Current: func(ctx context.Context) (oit.Identity, string, error) {
				who, e := identities.Organization(ctx, oit.Request{Agent: agent, Sessions: map[string]string{user.Ledger: login.Token}})
				return who, channel, e
			}}
		}
		first, second := host("alice", "oit"), host("alice", "oit")
		open := func(event string) collaboration.Intent {
			id, want := ask("bob", batch("alice", event))
			i := collaboration.Intent{Employee: users["alice"], RequestID: id}
			check(commit(func(tx pgx.Tx) error {
				var e error
				i.Shown, e = collaboration.Review(ctx, tx, id, i.Employee)
				return e
			}))
			if i.Shown != want {
				t.Fatal("wrong display")
			}
			return i
		}
		a, b := open("button"), open("text")
		prove := func(i collaboration.Intent, action string) string {
			i.Action = action
			return sign(i)
		}
		yes, no := prove(a, "approved"), prove(a, "rejected")
		button := collaboration.Reply{RequestID: a.RequestID, Button: "approved"}
		submit := func(h collaboration.ReplyHost, i collaboration.Intent, r collaboration.Reply, proof string, want collaboration.ReplyResult) error {
			t.Helper()
			return commit(func(tx pgx.Tx) error {
				got, e := h.Respond(ctx, tx, i, r, proof)
				if e == nil && got != want {
					t.Fatalf("got %+v want %+v", got, want)
				}
				return e
			})
		}
		none := collaboration.ReplyResult{}
		denied(submit(collaboration.ReplyHost{Key: key}, a, button, yes, none))
		denied(submit(host("alice", "wechat-group"), a, button, yes, none))
		denied(submit(host("alice", "wecom-group"), a, button, yes, none))
		wrong := host("bob", "oit")
		denied(submit(wrong, a, button, yes, none))
		// A real employee who is not the handler cannot even elicit clarification.
		foreign := a
		foreign.Employee = users["bob"]
		denied(submit(wrong, foreign, collaboration.Reply{Text: "同意"}, "", none))
		denied(submit(first, a, button, no, none))
		denied(submit(first, a, button, "", none))
		for _, r := range []collaboration.Reply{
			{Text: "同意"}, {Text: "同意请求 " + b.RequestID}, {Text: "同意还是拒绝 " + a.RequestID},
			{Text: "不同意请求 " + a.RequestID}, {Button: "approved"}, {RequestID: a.RequestID, Button: "approved", Text: "拒绝"},
		} {
			check(submit(first, a, r, yes, collaboration.ReplyResult{State: "pending", Clarify: true}))
		}
		check(submit(first, a, button, yes, collaboration.ReplyResult{State: "approved", Applied: true}))
		db.Reset()
		check(submit(second, a, collaboration.Reply{Text: "拒绝请求 " + a.RequestID}, no, collaboration.ReplyResult{State: "approved"}))
		check(submit(first, a, button, yes, collaboration.ReplyResult{State: "approved"}))
		check(submit(second, b, collaboration.Reply{Text: "我拒绝协作请求 " + b.RequestID + "。"}, prove(b, "rejected"), collaboration.ReplyResult{State: "rejected", Applied: true}))
		check(submit(first, b, collaboration.Reply{RequestID: b.RequestID, Button: "approved"}, prove(b, "approved"), collaboration.ReplyResult{State: "rejected"}))
		c := open("unbound")
		check(identities.Stop(ctx, oit.Binding{Agent: "alice", Identity: c.Employee}, oit.Unbound))
		denied(submit(second, c, collaboration.Reply{Text: "同意请求 " + c.RequestID}, prove(c, "approved"), none))
		check(db.QueryRow(ctx, `SELECT 1 FROM collaboration_requests
 HAVING count(*) FILTER (WHERE id=$1 AND state='approved' AND decided_by='alice')=1
 AND count(*) FILTER (WHERE id=$2 AND state='rejected' AND decided_by='alice')=1
 AND count(*) FILTER (WHERE id=$3 AND state='pending' AND decided_by IS NULL)=1`, a.RequestID, b.RequestID, c.RequestID).Scan(nil))
		t.Log("signed button and text shared one decision per request, unbound request pending")
		return
	}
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
	testWithdrawal(t, db, users["bob"], scope, run)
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
		key, sign := signer(t)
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
		_, e := collaboration.Ask(ctx, tx, "buyer", "audit", want.TaskID, scope)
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
	check(identities.Stop(ctx, oit.Binding{Agent: "alice", Identity: users["alice"]}, oit.Unbound))
	denied(decide(id, "alice", "approved"))
	inspect(id, want.TaskID, "alice", true, none)
	inspect(id, want.TaskID, "alice", false, none)
}
