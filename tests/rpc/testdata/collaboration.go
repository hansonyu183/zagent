//go:build collaboration

// Built by tests.rpc.collaboration in the temporary #72 + #122 integration tree.
package rpc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/dispatch"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	org "github.com/hansonyu183/zagent/internal/organization"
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
	id, approver, mode, parent, actor string
	batch                             scheduler.Batch
	ref                               collaboration.BatchRef
	request                           collaboration.Request
}

func (tc trial) key() freehandhost.TaskAttempt {
	return freehandhost.TaskAttempt{TaskID: tc.request.TaskID, Agent: tc.ref.Agent, BatchID: tc.batch.ID, Attempt: tc.batch.Attempt}
}

func TestHandoff(t *testing.T)  { handoff(t, "matrix") }
func TestWithdraw(t *testing.T) { handoff(t, "withdraw") }
func TestDispatch(t *testing.T) { handoff(t, "dispatch") }

func handoff(t *testing.T, scenario string) {
	withdraw, cross := scenario != "matrix", scenario == "dispatch"
	db, service := platform(t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, db, fn) }
	sessions := map[string]oit.Request{}
	for agent, operator := range operators {
		login := oittest.LoginAs(t, "trial", operator)
		sessions[agent] = oit.Request{Agent: agent, Sessions: map[string]string{"trial": login.Token}}
	}
	decide := func(tc trial, action string) {
		// Close the display transaction before asking for a fresh proof.
		if !t.Run(tc.ref.Occurrence+"-"+action, func(t *testing.T) {
			user, err := service.Organization(ctx, sessions[tc.approver])
			check(t, err)
			intent := collaboration.Intent{Employee: user, RequestID: tc.id, Action: action}
			review := collaboration.Review
			if action == "revoked" {
				review = collaboration.ReviewRevocation
			}
			check(t, commit(func(tx pgx.Tx) error {
				var err error
				intent.Shown, err = review(ctx, tx, tc.id, user)
				return err
			}))
			if intent.Shown != tc.request {
				t.Fatal("unexpected collaboration display")
			}
			t.Setenv("ZA39_BIN", filepath.Join(os.Getenv("ZA39_BIN"), operators[tc.approver]))
			key, sign := signer(t)
			proof := sign(intent)
			check(t, commit(func(tx pgx.Tx) error {
				return collaboration.ApplySignedIntent(ctx, tx, intent, key, proof)
			}))
		}) {
			t.FailNow()
		}
	}
	_, err := db.Exec(ctx, scheduler.Schema+collaboration.Schema+scheduler.TaskSchema)
	check(t, err)
	queue := scheduler.Queue{DB: db}
	conflict := errors.New("scheduler conflict")
	call := func(agent string, q scheduler.Request) (any, error) {
		t.Helper()
		raw, err := json.Marshal(q)
		check(t, err)
		host := q.Action == "resume" || q.Action == "configure"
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
	pairs := [][3]string{{"alice", "bob", "bob"}, {"bob", "buyer", "alice"}, {"audit", "alice", "alice"}, {"buyer", "audit", "bob"}}
	if cross {
		// Same synthetic manager → lead → worker chain as #72, in the trial ledger.
		directory, err := org.New(ctx, db, service, func(context.Context, string) (org.Snapshot, error) {
			return org.Snapshot{Ledger: "trial", People: []org.Person{
				{Operator: "manager", State: org.Active, Top: true},
				{Operator: "lead", State: org.Active, Superior: "manager"},
				{Operator: "worker", State: org.Active, Superior: "lead"},
			}}, nil
		})
		check(t, err)
		check(t, directory.Refresh(ctx, "trial"))
		if !errors.Is(directory.CheckDispatch(ctx, "alice", "bob"), oit.ErrDenied) {
			t.Fatal("reverse dispatch admitted")
		}
		pairs = [][3]string{{"bob", "buyer", "alice"}, {"bob", "alice", "alice"}}
	}
	const plan = "echo"
	newPlan := func(agent string) {
		must(agent, scheduler.Request{Action: "plan", Plan: plan, Kind: "event", Task: "synthetic echo"})
	}
	register := func(tc *trial) {
		ref := tc.ref
		check(t, queue.SignalTask(ctx, ref.Agent, ref.Plan, ref.Occurrence, func(tx pgx.Tx) (string, error) {
			var task collaboration.Task
			var err error
			if tc.parent == "" {
				task, err = collaboration.RegisterTask(ctx, tx, ref)
			} else {
				task, err = collaboration.RegisterChild(ctx, tx, tc.parent, tc.actor, ref, org.CheckDispatchIn(tx))
			}
			if err != nil {
				return "", err
			}
			if task.Owner != ref.Agent || task.Paused {
				return "", governance.Forbidden
			}
			tc.request.TaskID = task.ID
			if tc.request.Requester != "" {
				tc.id, err = collaboration.Ask(ctx, tx, tc.request.Requester, ref.Agent, task.ID, tc.request.Scope)
			}
			return task.ID, err
		}))
		tc.batch = claim(*tc, "running")
		var taskID string
		check(t, db.QueryRow(ctx, "SELECT collaboration_id::text FROM scheduler_batches WHERE id=$1", tc.batch.ID).Scan(&taskID))
		if taskID != tc.request.TaskID {
			t.Fatal("claimed another task")
		}
		check(t, report(*tc, "wait"))
	}
	var trials []trial
	var modes []string
	if !withdraw {
		modes = strings.Split(os.Getenv("ZA49_MODES"), ",")
	}
	for _, pair := range pairs {
		from, to := pair[0], pair[1]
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
		newPlan(to)
		var parent string
		actor := to
		if withdraw && !(cross && to == "buyer") {
			if cross {
				actor = from
				newPlan(actor)
			}
			ref := collaboration.BatchRef{Agent: actor, Plan: plan, Occurrence: "parent"}
			root := trial{ref: ref}
			register(&root)
			parent = root.request.TaskID
		}
		for _, mode := range modes {
			ref := collaboration.BatchRef{Agent: to, Plan: plan, Occurrence: from + "-" + mode}
			scope := collaboration.Scope{Origin: "synthetic", Purpose: "echo", Work: "ping", Data: "synthetic token", Operation: "text only", Expected: "one pong token for this task"}
			if mode == "interrupt" {
				scope.Work, scope.Operation, scope.Expected = "interrupt", "synthetic shell marker and sleep", "no disclosure"
			}
			tc := trial{actor: actor, parent: parent, ref: ref, approver: pair[2], mode: mode, request: collaboration.Request{Requester: from, Department: from, Responder: to, Scope: scope}}
			register(&tc)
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
	var runs freehandhost.TaskRuns
	type outcome struct {
		reply string
		err   error
	}
	start := func(tc trial) (<-chan outcome, error) {
		r, err := approved(tc)
		if err != nil {
			return nil, err
		}
		if err := report(tc, "submit"); err != nil {
			return nil, err
		}
		done := make(chan outcome, 1)
		go func() {
			reply, err := runs.Run(ctx, db, tc.key(), "collab:"+tc.ref.Occurrence+":work:"+r.Scope.Work)
			done <- outcome{reply, err}
		}()
		return done, nil
	}
	var control trial
	var pending <-chan outcome
	execute := func(tc trial) (string, error) {
		done, err := start(tc)
		if err != nil {
			return "", err
		}
		if !withdraw {
			result := <-done
			return result.reply, result.err
		}
		checkpoint(t, "running "+tc.ref.Agent)
		if cross {
			key, other := tc.key(), control.key()
			if _, err := runs.Run(ctx, db, key, "duplicate"); !errors.Is(err, freehand.ErrConflict) {
				t.Fatal("duplicate active registration", err)
			}
			wrong := [4]freehandhost.TaskAttempt{key, key, key, key}
			wrong[0].TaskID = other.TaskID
			wrong[1].BatchID = other.BatchID
			wrong[2].Agent = other.Agent
			wrong[3].Attempt--
			for _, k := range wrong {
				if runs.Interrupt(k) {
					t.Fatal("mismatched interrupt")
				}
			}
		}
		if tc.mode == "interrupt" {
			matched := false
			check(t, dispatch.WithdrawAndNotify(ctx, db, tc.actor, tc.parent, func(e dispatch.Execution) {
				key := freehandhost.TaskAttempt{TaskID: e.Task, Agent: e.Agent, BatchID: e.Batch, Attempt: e.Attempt}
				if key != tc.key() {
					t.Fatal("unexpected execution notice")
				}
				if _, err := approved(tc); !errors.Is(err, governance.Forbidden) {
					t.Fatal("withdrawn task remained approved", err)
				}
				matched = runs.Interrupt(key)
			}))
			if !matched {
				t.Fatal("withdrawal missed active attempt")
			}
		} else {
			// Intentionally omit the callback to test a late provider reply.
			check(t, dispatch.Withdraw(ctx, db, tc.actor, tc.parent))
		}
		checkpoint(t, "fenced "+tc.ref.Agent)
		select {
		case result := <-done:
			if runs.Interrupt(tc.key()) {
				t.Fatal("retained completed handle")
			}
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
		reply, err := freehand.RunTask(ctx, freehandhost.Command(db)(ctx, r.Requester), "collab:"+tc.ref.Occurrence+":return:"+result)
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
		decide(tc, "approved")
		_, err := approved(tc)
		check(t, err)
		check(t, report(tc, "resume"))
		if !withdraw && report(tc, "resume") != conflict {
			t.Fatal("accepted duplicate resume")
		}
		tc.batch = claim(tc, "running")
		if cross && tc.mode == "late" {
			control = tc
			pending, err = start(tc)
			check(t, err)
			continue
		}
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
			decide(tc, "revoked")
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
	if cross {
		checkpoint(t, "resume control")
		result := <-pending
		check(t, result.err)
		if runs.Interrupt(control.key()) {
			t.Fatal("completed control handle retained")
		}
		if result.reply != "pong-"+control.ref.Occurrence {
			t.Fatal("wrong control result")
		}
		check(t, release(control, result.reply))
		check(t, report(control, "done"))
	}
}
