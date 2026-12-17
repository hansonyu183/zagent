package management

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/recovery"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/internal/toolkit"
	"github.com/hansonyu183/zagent/tests/management/collabfixture"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTransferHistory(t *testing.T) {
	// LOGIN FIXTURE
	name := os.Getenv("ZA57_DATABASE")
	t.Setenv("PGDATABASE", name)
	_, err = db.Exec(ctx, scheduler.TaskSchema+sandbox.Schema+toolkit.Schema)
	check(err)
	service := &recovery.Service{DB: db, Socket: "unused", Image: "unused"}
	check(service.Setup(ctx))
	capture := func() (string, string) {
		dir := t.TempDir()
		check(recovery.CapturePlatform(service, ctx, dir))
		data, err := os.ReadFile(filepath.Join(dir, "platform.dump"))
		check(err)
		snapshot := fmt.Sprintf("%x", sha256.Sum256(data))
		return dir, snapshot
	}
	activate := func(dst *pgxpool.Pool, agent string) {
		identities, e := oit.New(ctx, dst, oittest.Server, nil, nil)
		check(e)
		directory := governance.Directory{Identities: identities}
		u := f.Users[agent]
		check(pgx.BeginFunc(ctx, dst, func(tx pgx.Tx) error {
			_, err := directory.Associate(ctx, tx, governance.Association{Agent: agent, Ledger: u.Ledger, Operator: u.Operator})
			return err
		}))
		check(identities.Connect(ctx, oit.Binding{Agent: agent, Identity: u}, oittest.LoginAs(t, u.Ledger, u.Operator).Token))
		check(pgx.BeginFunc(ctx, dst, func(tx pgx.Tx) error {
			enabled := true
			if _, err := directory.Activate(ctx, tx, governance.Activation{Agent: agent, Enabled: &enabled}); err != nil {
				return err
			}
			if _, err := governance.SaveTemplate(ctx, tx, governance.Template{Name: "schedule", Rules: map[string]string{"tool:scheduler": "allow"}}); err != nil {
				return err
			}
			_, err := governance.Assign(ctx, tx, governance.Assignment{Scope: "agent:" + agent, Template: "schedule"})
			return err
		}))

	}
	// EXECUTION HISTORY
	request, task := f.Ask("buyer", f.Batch("bob", "first", ""))
	f.Ask("buyer", f.Batch("bob", "second", "existing-receipt"))
	var reply scheduler.Request
	reply.Action = "resume"
	check(db.QueryRow(ctx, "SELECT id,attempt FROM scheduler_batches WHERE collaboration_id=$1", task.TaskID).Scan(&reply.ID, &reply.Attempt))
	queue := func(pool *pgxpool.Pool, q scheduler.Request, code int) any {
		t.Helper()
		raw, e := json.Marshal(q)
		check(e)
		r := (scheduler.Queue{DB: pool}).Handle(ctx, "bob", q.Action == "signal" || q.Action == "resume" || q.Action == "tick", raw)
		if r.Code != code {
			t.Fatalf("%s: got %d want %d", q.Action, r.Code, code)
		}
		return r.Data
	}
	// Use a concrete resource already allowed by the same policy. A bound user's
	// unscoped review plan alone would hit the OIT scope guard before ownership.
	var queued string
	for _, plan := range []string{"move", "keep"} {
		queue(db, scheduler.Request{Action: "plan", Plan: plan, Task: "checkpoint", Kind: "event", Resource: "tool:scheduler"}, 200)
		queue(db, scheduler.Request{Action: "signal", Plan: plan, Kind: "event", Event: "one"}, 200)
		check(commit(func(tx pgx.Tx) error {
			x, e := collaboration.RegisterTask(ctx, tx, collaboration.BatchRef{Agent: "bob", Plan: plan, Occurrence: "one"})
			if plan == "move" {
				queued = x.ID
			}
			return e
		}))
	}
	dir, snapshot := capture()
	spec := collaboration.TransferSpec{From: "bob", To: "alice", Tasks: []string{task.TaskID, queued}}
	check(db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&spec.ID))
	transfer := s.protected(command(s, collaboration.Transfer))
	call(transfer, "transfer", original, spec, 403)
	call(transfer, "transfer", admin, spec, 200)
	check(commit(func(tx pgx.Tx) error { return collaboration.Decide(ctx, tx, request, f.Users["alice"], "approved") }))
	control := queue(db, scheduler.Request{Action: "claim"}, 200).(scheduler.Batch)
	if control.Plan != "keep" {
		t.Fatal("transferred batch claimed")
	}
	queue(db, scheduler.Request{Action: "wait", ID: control.ID, Attempt: control.Attempt}, 200)
	idle := func(pool *pgxpool.Pool) {
		t.Helper()
		for _, op := range []string{"tick", "claim"} {
			if queue(pool, scheduler.Request{Action: op}, 200) != nil {
				t.Fatal("original agent admitted", op)
			}
		}
	}
	for _, phase := range []string{"before", "after"} {
		if phase == "after" {
			call(s.confirmTransfer, "accept", recipient, acceptance{Transfer: spec.ID, Task: task.TaskID}, 200)
		}
		queue(db, reply, 403)
		idle(db)
		check(db.QueryRow(ctx, `SELECT 1 FROM collaboration_current_tasks t
 JOIN collaboration_tasks a USING(id) JOIN collaboration_requests r ON r.task_id=t.id
 JOIN scheduler_batches b ON b.id=t.batch_id
 WHERE t.id=$1 AND t.owner='alice' AND t.transfer_id=$2 AND t.paused=$3
 AND (a.accepted_at IS NULL)=$3 AND r.id=$4 AND r.state='approved' AND r.decided_by='alice'
 AND b.state='waiting' AND b.attempt=$5 AND b.collaboration_id=t.id
 AND EXISTS(SELECT FROM scheduler_batches s JOIN collaboration_current_tasks m ON m.id=s.collaboration_id
 WHERE m.id=$6 AND m.owner='alice' AND m.transfer_id=$2 AND s.state='queued' AND s.attempt=0)`,
			task.TaskID, spec.ID, phase == "before", request, reply.Attempt, queued).Scan(nil))
		func() {
			target := "za_restore_" + name + "_" + phase
			check(recovery.RestorePlatform(ctx, snapshot, dir, target))
			defer func() { _, e := db.Exec(ctx, "DROP DATABASE "+pgx.Identifier{target}.Sanitize()); check(e) }()
			dst, e := pgxpool.New(ctx, "dbname="+target)
			check(e)
			defer dst.Close()
			release := func(plan string) error { return recovery.Reconcile(ctx, target, name, snapshot, "bob", plan) }
			check(release(""))
			activate(dst, "bob")
			for _, plan := range []string{"review", "move"} {
				if release(plan) != recovery.Conflict {
					t.Fatal("released transferred plan", plan)
				}
			}
			check(release("keep"))
			queue(dst, reply, 409)
			idle(dst)
			check(dst.QueryRow(ctx, `SELECT 1 WHERE NOT EXISTS(SELECT FROM collaboration_tasks)
 AND NOT EXISTS(SELECT FROM collaboration_requests)
 AND NOT EXISTS(SELECT FROM collaboration_transfers)
 AND (SELECT count(*) FROM recovery_batches WHERE original->>'collaboration_id' IN ($1,$2))=2
 AND (SELECT count(*) FROM scheduler_batches)=1
 AND EXISTS(SELECT FROM scheduler_batches WHERE plan='keep' AND state='waiting' AND attempt=2)
 AND NOT EXISTS(SELECT FROM scheduler_plans WHERE plan IN ('move','review'))`, task.TaskID, queued).Scan(nil))
			t.Log(phase, "acceptance: source and restored queues refused original agent; only unselected control released")
		}()
	}
}
