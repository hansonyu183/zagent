package collaboration_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/dispatch"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Local decomposition exercises withdrawal without fabricating personnel links.
func testWithdrawal(t *testing.T, db *pgxpool.Pool, user oit.Identity, scope collaboration.Scope, run func(string, scheduler.Request) any) {
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	deny := func(err error) {
		t.Helper()
		if !errors.Is(err, governance.Forbidden) {
			t.Fatalf("expected denial: %v", err)
		}
	}
	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, db, fn) }
	const agent = "bob"
	type work struct{ task, request string }
	create := func(event, parent string) work {
		t.Helper()
		run(agent, scheduler.Request{Action: "signal", Kind: "event", Plan: "review", Event: event})
		ref := collaboration.BatchRef{Agent: agent, Plan: "review", Occurrence: event}
		var w work
		check(commit(func(tx pgx.Tx) error {
			var task collaboration.Task
			var err error
			if parent == "" {
				task, err = collaboration.RegisterTask(ctx, tx, ref)
			} else {
				task, err = collaboration.RegisterChild(ctx, tx, parent, agent, ref, nil)
			}
			if err != nil {
				return err
			}
			w.task = task.ID
			w.request, err = collaboration.Ask(ctx, tx, "buyer", agent, task.ID, scope)
			return err
		}))
		return w
	}
	take := func() scheduler.Batch { return run(agent, scheduler.Request{Action: "claim"}).(scheduler.Batch) }
	approve := func(w work) error {
		return commit(func(tx pgx.Tx) error { return collaboration.Decide(ctx, tx, w.request, user, "approved") })
	}
	wait := func() scheduler.Batch {
		b := take()
		run(agent, scheduler.Request{Action: "wait", ID: b.ID, Attempt: b.Attempt})
		return b
	}
	root := create("tree-root", "")
	wait()
	waiting := create("tree-wait", root.task)
	old := wait()
	finished := create("tree-done", root.task)
	check(approve(finished))
	done := take()
	run(agent, scheduler.Request{Action: "submit", ID: done.ID, Attempt: done.Attempt, Reference: "synthetic-submit"})
	run(agent, scheduler.Request{Action: "done", ID: done.ID, Attempt: done.Attempt, Evidence: "synthetic-receipt"})
	running := create("tree-running", root.task)
	check(approve(running))
	active := take()
	queued := create("tree-queued", waiting.task)
	deny(dispatch.Withdraw(ctx, db, "alice", root.task))
	check(commit(func(tx pgx.Tx) error {
		_, err := collaboration.Approved(ctx, tx, running.request, running.task, agent)
		return err
	}))
	check(dispatch.Withdraw(ctx, db, agent, root.task))
	db.Reset()
	check(dispatch.Withdraw(ctx, db, agent, root.task))
	deny(approve(queued))
	deny(approve(waiting))
	check(commit(func(tx pgx.Tx) error {
		_, err := collaboration.Approved(ctx, tx, running.request, running.task, agent)
		deny(err)
		_, err = collaboration.RegisterChild(ctx, tx, root.task, agent, collaboration.BatchRef{Agent: agent, Plan: "review", Occurrence: "tree-queued"}, nil)
		deny(err)
		return nil
	}))
	for _, q := range []scheduler.Request{
		{Action: "resume", ID: old.ID, Attempt: old.Attempt},
		{Action: "done", ID: active.ID, Attempt: active.Attempt},
	} {
		raw, err := json.Marshal(q)
		check(err)
		if (scheduler.Queue{DB: db}).Handle(ctx, agent, q.Action == "resume", raw).Code != 409 {
			t.Fatal("accepted late response")
		}
	}
	if run(agent, scheduler.Request{Action: "claim"}) != nil {
		t.Fatal("replayed withdrawn work")
	}
	var stopped, complete int
	check(db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE b.state='cancelled' AND t.withdrawn_at IS NOT NULL
 AND r.stopped_at IS NOT NULL AND r.state=CASE WHEN r.id=$1 THEN 'revoked' ELSE 'cancelled' END),
 count(*) FILTER (WHERE b.state='done' AND b.operation_ref='synthetic-submit' AND b.evidence='synthetic-receipt'
 AND t.withdrawn_at IS NULL AND r.state='approved' AND r.stopped_at IS NULL)
 FROM collaboration_tasks t JOIN scheduler_batches b ON b.id=t.batch_id
 JOIN collaboration_requests r ON r.task_id=t.id WHERE b.occurrence LIKE 'tree-%'`, running.request).Scan(&stopped, &complete))
	if stopped != 4 || complete != 1 {
		t.Fatalf("stopped=%d preserved=%d", stopped, complete)
	}
}
