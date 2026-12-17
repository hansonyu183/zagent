// Package collabfixture provisions disposable identities and actual waiting batches.
package collabfixture

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Fixture struct {
	Scope      collaboration.Scope
	Run        func(string, scheduler.Request) any
	Users      map[string]oit.Identity
	Identities *oit.Service
	Batch      func(agent, event, evidence string) collaboration.BatchRef
	Ask        func(string, collaboration.BatchRef) (string, collaboration.Request)
}

func New(t *testing.T, ctx context.Context, db *pgxpool.Pool) Fixture {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := db.Exec(ctx, governance.Schema+scheduler.Schema+collaboration.Schema)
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
		r := queue.Handle(ctx, agent, q.Action == "signal" || q.Action == "resume", raw)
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
		run(agent, scheduler.Request{Action: "plan", Plan: "review", Task: "同一段任务说明", Resource: scheduler.Permission, Kind: "event"})
	}
	batch := func(agent, event, evidence string) collaboration.BatchRef {
		t.Helper()
		run(agent, scheduler.Request{Action: "signal", Kind: "event", Plan: "review", Event: event})
		b := run(agent, scheduler.Request{Action: "claim"}).(scheduler.Batch)
		run(agent, scheduler.Request{Action: "wait", Evidence: evidence, ID: b.ID, Attempt: b.Attempt})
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

	return Fixture{Users: users, Identities: identities, Batch: batch, Ask: ask, Scope: scope, Run: run}
}
