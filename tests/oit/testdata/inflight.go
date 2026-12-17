package organization_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/oit"
	org "github.com/hansonyu183/zagent/internal/organization"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestInFlightDeparture(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, "")
	check(err)
	defer db.Close()
	_, err = db.Exec(ctx, scheduler.Schema+collaboration.Schema+scheduler.TaskSchema)
	check(err)
	ids, err := oit.New(ctx, db, "", nil, nil)
	check(err)
	roster := org.Snapshot{Ledger: "trial", People: []org.Person{
		{Operator: "worker", State: org.Active, Top: true},
		{Operator: "manager", State: org.Active, Top: true},
	}}
	d, err := org.New(ctx, db, ids, func(context.Context, string) (org.Snapshot, error) { return roster, nil })
	check(err)
	check(d.Refresh(ctx, "trial"))
	queue := scheduler.Queue{DB: db}
	call := func(agent string, q scheduler.Request, want int) any {
		t.Helper()
		raw, err := json.Marshal(q)
		check(err)
		r := queue.Handle(ctx, agent, q.Action == "configure", raw)
		if r.Code != want {
			t.Fatalf("%s %s status %d", agent, q.Action, r.Code)
		}
		return r.Data
	}
	for _, agent := range []string{"alice", "bot"} {
		call(agent, scheduler.Request{Action: "plan", Plan: "echo", Kind: "event", Task: "synthetic echo"}, 200)
	}
	call("alice", scheduler.Request{Action: "configure", Slots: 2}, 200)
	start := func(agent, occurrence string) freehandhost.TaskAttempt {
		ref := collaboration.BatchRef{Agent: agent, Plan: "echo", Occurrence: occurrence}
		var k freehandhost.TaskAttempt
		check(queue.SignalTask(ctx, agent, ref.Plan, occurrence, func(tx pgx.Tx) (string, error) {
			task, err := collaboration.RegisterTask(ctx, tx, ref)
			k.TaskID = task.ID
			return task.ID, err
		}))
		b := call(agent, scheduler.Request{Action: "claim"}, 200).(scheduler.Batch)
		k.Agent, k.BatchID, k.Attempt = agent, b.ID, b.Attempt
		call(agent, scheduler.Request{Action: "submit", ID: b.ID, Attempt: b.Attempt, Reference: k.TaskID}, 200)
		return k
	}
	var runs freehandhost.TaskRuns
	held := start("alice", "held")
	reply, err := d.RunTask(ctx, &runs, held, "collab:held:work:ping")
	check(err)
	if reply != "pong-held" {
		t.Fatal("missing staged result")
	}
	keys := []freehandhost.TaskAttempt{start("alice", "user"), start("bot", "dedicated")}
	done := make(chan error, len(keys))
	for _, k := range keys {
		go func() {
			text, err := d.RunTask(ctx, &runs, k, "collab:"+k.Agent+":work:interrupt")
			if text != "" {
				err = errors.New("disclosed result")
			}
			done <- err
		}()
	}
	fmt.Println("running")
	var signal string
	if _, err := fmt.Scanln(&signal); err != nil || signal != "depart" {
		t.Fatal("missing execution evidence")
	}
	roster.People[0].ConfirmedDeparture = true
	check(d.Refresh(ctx, "trial"))
	for range keys {
		if err := <-done; !errors.Is(err, freehand.ErrCancelled) || !errors.Is(err, oit.ErrDenied) {
			t.Fatalf("missing cancellation receipt: %v", err)
		}
	}
	if err := d.CheckAttempt(ctx, held); err == nil {
		_, _ = freehand.RunTask(ctx, freehandhost.Command(db)(ctx, held.Agent), "collab:held:return:"+reply)
		t.Fatal("released staged result")
	} else if !errors.Is(err, oit.ErrDenied) {
		t.Fatal(err)
	}
	for _, k := range append(keys, held) {
		call(k.Agent, scheduler.Request{Action: "progress", ID: k.BatchID, Attempt: k.Attempt, Progress: "next"}, 403)
		call(k.Agent, scheduler.Request{Action: "done", ID: k.BatchID, Attempt: k.Attempt, Evidence: "received"}, 403)
	}
}
