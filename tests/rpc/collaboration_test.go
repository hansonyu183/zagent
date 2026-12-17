//go:build collaboration

// Only in the temporary #120 + #122 integration tree. No task queue or channel is emulated.
package rpc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/dispatch"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { oittest.Run(m) }

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func platform(t *testing.T) (*pgxpool.Pool, *oit.Service) {
	if os.Getenv("ZA39_DATABASE") == "" {
		t.Skip("run tests.rpc.collaboration")
	}
	db, err := pgxpool.New(context.Background(), "")
	check(t, err)
	t.Cleanup(db.Close)
	service, err := oit.New(context.Background(), db, oittest.Server, nil, nil)
	check(t, err)
	return db, service
}

var operators = map[string]string{"alice": "worker", "bob": "manager"}

func TestBindings(t *testing.T) {
	_, service := platform(t)
	for agent, operator := range operators {
		login := oittest.LoginAs(t, "trial", operator)
		binding := oit.Binding{Agent: agent, Identity: oit.Identity{Ledger: "trial", Operator: operator}}
		check(t, service.Connect(context.Background(), binding, login.Token))
	}
}

func checkpoint(t *testing.T, phase string) {
	t.Helper()
	fmt.Println(phase)
	var resume string
	if _, err := fmt.Scanln(&resume); err != nil || resume != "continue" {
		t.Fatal("missing independent check", phase)
	}
}

type trial struct {
	id, approver, mode, parent string
	batch                      scheduler.Batch
	ref                        collaboration.BatchRef
	request                    collaboration.Request
}

func TestHandoff(t *testing.T)  { handoff(t, false) }
func TestWithdraw(t *testing.T) { handoff(t, true) }

func handoff(t *testing.T, withdraw bool) {
	db, service := platform(t)
	ctx := context.Background()
	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, db, fn) }
	sessions := map[string]oit.Request{}
	for agent, operator := range operators {
		login := oittest.LoginAs(t, "trial", operator)
		sessions[agent] = oit.Request{Agent: agent, Sessions: map[string]string{"trial": login.Token}}
	}
	// A current session verifies identity only. The fixture directly drives decisions.
	employee := func(user string) oit.Identity {
		id, err := service.Organization(ctx, sessions[user])
		check(t, err)
		return id
	}
	_, err := db.Exec(ctx, scheduler.Schema+collaboration.Schema+scheduler.TaskSchema)
	check(t, err)
	queue := scheduler.Queue{DB: db}
	conflict := errors.New("scheduler conflict")
	call := func(agent string, q scheduler.Request) (any, error) {
		t.Helper()
		raw, err := json.Marshal(q)
		check(t, err)
		host := q.Action == "signal" || q.Action == "resume" || q.Action == "configure"
		reply := queue.Handle(ctx, agent, host, raw)
		switch reply.Code {
		case 200:
			return reply.Data, nil
		case 409:
			return nil, conflict
		default:
			return nil, fmt.Errorf("%s %s batch %d/%d: got %d", agent, q.Action, q.ID, q.Attempt, reply.Code)
		}
	}
	must := func(agent string, q scheduler.Request) any {
		t.Helper()
		data, err := call(agent, q)
		check(t, err)
		return data
	}
	claim := func(tc trial, state string) scheduler.Batch {
		t.Helper()
		b, ok := must(tc.ref.Agent, scheduler.Request{Action: "claim"}).(scheduler.Batch)
		if !ok || b.State != state || b.Attempt != tc.batch.Attempt+1 || (tc.batch.ID != 0 && b.ID != tc.batch.ID) {
			t.Fatalf("unexpected claim for %s: %+v", tc.ref.Occurrence, b)
		}
		return b
	}
	report := func(tc trial, action string) error {
		t.Helper()
		q := scheduler.Request{Action: action, ID: tc.batch.ID, Attempt: tc.batch.Attempt}
		switch action {
		case "submit":
			q.Reference = tc.id
		case "done":
			q.Evidence = "received"
		case "denied":
			q.Progress = tc.mode
		case "unresolved":
			q.Evidence = "delivery unconfirmed"
		}
		_, err := call(tc.ref.Agent, q)
		return err
	}
	// Each responder has one plan. Only the occurrence distinguishes its batches.
	var trials []trial
	for _, pair := range [][3]string{{"alice", "bob", "bob"}, {"bob", "buyer", "alice"}, {"audit", "alice", "alice"}, {"buyer", "audit", "bob"}} {
		from, to := pair[0], pair[1]
		const plan = "echo"
		modes := []string{"pause", "revoke", "send", "expire"}
		if withdraw {
			switch to {
			case "alice", "bob":
				modes = []string{"interrupt"}
			case "buyer":
				modes = []string{"late"}
			default:
				continue
			}
		}
		must(to, scheduler.Request{Action: "plan", Plan: plan, Kind: "event", Task: "synthetic echo"})
		var parent string
		if withdraw {
			ref := collaboration.BatchRef{Agent: to, Plan: plan, Occurrence: "parent"}
			must(to, scheduler.Request{Action: "signal", Plan: plan, Kind: "event", Event: ref.Occurrence})
			check(t, commit(func(tx pgx.Tx) error {
				task, err := collaboration.RegisterTask(ctx, tx, ref)
				parent = task.ID
				return err
			}))
			root := trial{ref: ref}
			root.batch = claim(root, "running")
			check(t, report(root, "wait"))
		}
		for _, mode := range modes {
			ref := collaboration.BatchRef{Agent: to, Plan: plan, Occurrence: from + "-" + mode}
			must(to, scheduler.Request{Action: "signal", Plan: ref.Plan, Kind: "event", Event: ref.Occurrence})
			scope := collaboration.Scope{Origin: "synthetic", Purpose: "echo", Work: "ping", Data: "synthetic token", Operation: "text only", Expected: "one pong token for this task"}
			if mode == "interrupt" {
				scope.Work, scope.Operation, scope.Expected = "interrupt", "synthetic shell marker and sleep", "no disclosure"
			}
			tc := trial{parent: parent, ref: ref, approver: pair[2], mode: mode, request: collaboration.Request{Requester: from, Department: from, Responder: to, Scope: scope}}
			check(t, commit(func(tx pgx.Tx) error {
				var task collaboration.Task
				var err error
				if withdraw {
					task, err = collaboration.RegisterChild(ctx, tx, parent, to, ref, nil)
				} else {
					task, err = collaboration.RegisterTask(ctx, tx, ref)
				}
				if err != nil {
					return err
				}
				if task.Owner != to || task.Paused {
					return governance.Forbidden
				}
				tc.request.TaskID = task.ID
				tc.id, err = collaboration.Ask(ctx, tx, from, to, task.ID, scope)
				return err
			}))
			tc.batch = claim(tc, "running")
			var taskID string
			check(t, db.QueryRow(ctx, "SELECT collaboration_id::text FROM scheduler_batches WHERE id=$1", tc.batch.ID).Scan(&taskID))
			if taskID != tc.request.TaskID {
				t.Fatal("claimed another task")
			}
			check(t, report(tc, "wait"))
			trials = append(trials, tc)
		}
	}
	// Read in a fresh transaction for each step. No locks span an inference.
	approved := func(tc trial) (collaboration.Request, error) {
		var r collaboration.Request
		err := commit(func(tx pgx.Tx) error {
			var err error
			r, err = collaboration.Approved(ctx, tx, tc.id, tc.request.TaskID, tc.request.Responder)
			return err
		})
		if err == nil && r != tc.request {
			t.Fatal("approval scope changed")
		}
		return r, err
	}
	command := freehandhost.Command(db)
	execute := func(tc trial) (string, error) {
		r, err := approved(tc)
		if err != nil {
			return "", err
		}
		if err := report(tc, "submit"); err != nil {
			return "", err
		}
		message := "collab:" + tc.ref.Occurrence + ":work:" + r.Scope.Work
		cmd := command(ctx, r.Responder)
		if !withdraw {
			return freehand.RunTask(ctx, cmd, message)
		}
		turn, cancel := context.WithCancel(ctx)
		defer cancel()
		type outcome struct {
			reply string
			err   error
		}
		done := make(chan outcome, 1)
		go func() {
			reply, err := freehand.RunTask(turn, cmd, message)
			done <- outcome{reply, err}
		}()
		checkpoint(t, "running "+r.Responder)
		check(t, dispatch.Withdraw(ctx, db, r.Responder, tc.parent))
		checkpoint(t, "fenced "+r.Responder)
		if tc.mode == "interrupt" {
			// The test host still owns this exact turn. No cancellation by PID.
			if _, err := approved(tc); !errors.Is(err, governance.Forbidden) {
				t.Fatal("withdrawn task remained approved", err)
			}
			cancel()
		}
		select {
		case result := <-done:
			return result.reply, result.err
		case <-time.After(10 * time.Second):
			t.Fatal("missing terminal receipt")
			return "", freehand.ErrUnknown
		}
	}
	release := func(tc trial, result string) error {
		r, err := approved(tc)
		if err != nil {
			return err
		}
		if err := report(tc, "progress"); err != nil {
			return err
		}
		reply, err := freehand.RunTask(ctx, command(ctx, r.Requester), "collab:"+tc.ref.Occurrence+":return:"+result)
		check(t, err)
		if reply != "received" {
			t.Fatal("missing receipt")
		}
		return nil
	}
	if !withdraw {
		for _, tc := range trials {
			if _, err := execute(tc); !errors.Is(err, governance.Forbidden) {
				t.Fatal("pending execution", err)
			}
			if err := release(tc, "withheld"); !errors.Is(err, governance.Forbidden) {
				t.Fatal("pending release", err)
			}
		}
		checkpoint(t, "pending")
	}
	for _, tc := range trials {
		approver := employee(tc.approver)
		check(t, commit(func(tx pgx.Tx) error { return collaboration.Decide(ctx, tx, tc.id, approver, "approved") }))
		_, err := approved(tc)
		check(t, err)
		check(t, report(tc, "resume"))
		if !withdraw && report(tc, "resume") != conflict {
			t.Fatal("accepted duplicate resume")
		}
		tc.batch = claim(tc, "running")
		result, err := execute(tc)
		if tc.mode == "interrupt" {
			if !errors.Is(err, freehand.ErrCancelled) {
				t.Fatal("native interruption not confirmed", err)
			}
		} else {
			check(t, err)
			if result != "pong-"+tc.ref.Occurrence {
				t.Fatal("out-of-scope response")
			}
		}
		switch tc.mode {
		case "send":
			if _, err := execute(tc); err != conflict {
				t.Fatal("duplicate submission", err)
			}
			check(t, release(tc, result))
			check(t, report(tc, "done"))
			continue
		case "expire":
			// Keep approval valid. Only the real lease expires.
			must(tc.ref.Agent, scheduler.Request{Action: "configure", Lease: 1})
			check(t, report(tc, "progress"))
			time.Sleep(1100 * time.Millisecond)
			if err := release(tc, result); err != conflict {
				t.Fatal("expired release", err)
			}
			next := claim(tc, "checking")
			if next.Reference != tc.id {
				t.Fatal("lost checkpoint")
			}
			if _, err := execute(tc); err != conflict {
				t.Fatal("expired execution", err)
			}
			if err := release(tc, result); err != conflict {
				t.Fatal("expired release", err)
			}
			tc.batch = next
			check(t, report(tc, "unresolved"))
			continue
		case "pause":
			check(t, commit(func(tx pgx.Tx) error {
				return collaboration.PauseTask(ctx, tx, tc.request.TaskID, tc.request.Responder)
			}))
		case "revoke":
			approver = employee(tc.approver)
			check(t, commit(func(tx pgx.Tx) error { return collaboration.Revoke(ctx, tx, tc.id, approver) }))
		}
		if err := release(tc, result); !errors.Is(err, governance.Forbidden) {
			t.Fatal(tc.mode, "release", err)
		}
		if _, err := execute(tc); !errors.Is(err, governance.Forbidden) {
			t.Fatal(tc.mode, "next step", err)
		}
		if withdraw {
			if report(tc, "done") != conflict || must(tc.ref.Agent, scheduler.Request{Action: "claim"}) != nil {
				t.Fatal("withdrawn work accepted")
			}
		} else {
			check(t, report(tc, "denied"))
		}
	}
}
