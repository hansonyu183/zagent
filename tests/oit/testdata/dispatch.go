package scheduler_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	org "github.com/hansonyu183/zagent/internal/organization"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { oittest.Run(m) }

func TestPersonnelDispatch(t *testing.T) {
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	open := func(suffix string) *pgxpool.Pool {
		db, err := pgxpool.New(ctx, "dbname="+os.Getenv("ZA39_DATABASE")+suffix)
		check(err)
		t.Cleanup(db.Close)
		return db
	}
	db, east := open(""), open("_east")
	_, err := db.Exec(ctx, governance.Schema+scheduler.Schema+collaboration.Schema+scheduler.TaskSchema+`
 INSERT INTO gov_templates VALUES('schedule','{"tool:scheduler":"allow"}'),('reader','{"tool:scheduler":"allow","tool:oit":"allow"}');`)
	check(err)
	// Additional synthetic supervisors have no OIT role or data privileges.
	_, err = east.Exec(ctx, `INSERT INTO isolated.mup_user SELECT id,'A','N',pwd,id,'N'
 FROM isolated.mup_user CROSS JOIN (VALUES('lead'),('peer')) s(id) WHERE user_id='manager'`)
	check(err)
	ids, err := oit.New(ctx, db, oittest.Server, nil, nil)
	check(err)
	roster := org.Snapshot{Ledger: "east", People: []org.Person{
		{Operator: "manager", State: org.Active, Top: true},
		{Operator: "lead", State: org.Active, Superior: "manager"},
		{Operator: "peer", State: org.Active, Superior: "manager"},
		{Operator: "worker", State: org.Active, Superior: "lead"},
	}}
	directory, err := org.New(ctx, db, ids, func(context.Context, string) (org.Snapshot, error) { return roster, nil })
	check(err)
	check(directory.Refresh(ctx, "east"))
	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, db, fn) }
	run := func(agent string, q scheduler.Request) any {
		t.Helper()
		raw, err := json.Marshal(q)
		check(err)
		v := (scheduler.Queue{DB: db}).Handle(ctx, agent, false, raw)
		if v.Code != 200 {
			t.Fatalf("%s status %d", q.Action, v.Code)
		}
		return v.Data
	}
	const read = "operation:oit:sup.v_ab.by-number"
	agents := map[string]string{}
	var token string
	gov := governance.Directory{Identities: ids}
	for _, p := range roster.People {
		id := oit.Identity{Ledger: "east", Operator: p.Operator}
		owner, err := ids.Lookup(ctx, id)
		check(err)
		a := owner.Agent
		agents[p.Operator] = a
		c := oittest.LoginAs(t, id.Ledger, id.Operator)
		check(ids.Connect(ctx, oit.Binding{Agent: a, Identity: id}, c.Token))
		template := "schedule"
		plan := scheduler.Request{Action: "plan", Plan: "work", Kind: "event", Task: "delegate"}
		if p.Operator == "worker" {
			token = c.Token
			template = "reader"
			plan.Resource = read
			plan.Task = "AB-1"
		}
		check(commit(func(tx pgx.Tx) error {
			enabled := true
			if _, err := gov.Activate(ctx, tx, governance.Activation{Agent: a, Enabled: &enabled}); err != nil {
				return err
			}
			_, err := governance.Assign(ctx, tx, governance.Assignment{Scope: "agent:" + a, Template: template})
			return err
		}))
		run(a, plan)
	}

	// Queue.Handle(signal) commits independently. In this test build use the
	// original transaction primitive under the scheduler lock, so a rejected
	// edge can never become a claimable ordinary batch.
	attach := func(parent collaboration.Task, from, op, event string, want bool) collaboration.Task {
		t.Helper()
		actor, a := agents[from], agents[op]
		ref := collaboration.BatchRef{Agent: a, Plan: "work", Occurrence: event}
		var task collaboration.Task
		err := commit(func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, "SELECT 1 FROM scheduler_agents WHERE agent=$1 FOR UPDATE", a).Scan(nil); err != nil {
				return err
			}
			if err := scheduler.SignalInTest(ctx, tx, a, scheduler.Request{Plan: ref.Plan, Kind: "event", Event: event}); err != nil {
				return err
			}
			var err error
			if parent.ID == "" {
				task, err = collaboration.RegisterTask(ctx, tx, ref)
			} else {
				// Hold the published snapshot until the new edge commits.
				if err = tx.QueryRow(ctx, "SELECT 1 FROM org_snapshots WHERE ledger='east' FOR SHARE").Scan(nil); err != nil {
					return err
				}
				task, err = collaboration.RegisterChild(ctx, tx, parent.ID, actor, ref, directory.CheckDispatch)
			}
			return err
		})
		if !want {
			if !errors.Is(err, oit.ErrDenied) {
				t.Fatalf("unexpected %s outcome %v", event, err)
			}
			var clean bool
			check(db.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM scheduler_batches WHERE occurrence=$1)
 AND NOT EXISTS(SELECT FROM collaboration_tasks WHERE occurrence=$1)`, event).Scan(&clean))
			if !clean {
				t.Fatal("rejected dispatch survived rollback")
			}
			return task
		}
		check(err)
		check(db.QueryRow(ctx, `SELECT 1 FROM collaboration_current_tasks t JOIN scheduler_batches b ON b.id=t.batch_id
 WHERE b.collaboration_id=t.id AND t.id=$1 AND t.owner=$2 AND t.occurrence=$3
 AND coalesce(t.parent_id::text,'')=$4 AND t.dispatched_by=$5 AND NOT t.paused`, task.ID, a, event, parent.ID, actor).Scan(nil))
		return task
	}
	root := attach(collaboration.Task{}, "manager", "manager", "root", true)
	lead := attach(root, "manager", "lead", "direct", true)
	peer := attach(root, "manager", "peer", "parallel", true)
	worker := agents["worker"]
	claim := func() any { return run(worker, scheduler.Request{Action: "claim"}) }
	attach(peer, "peer", "worker", "unrelated", false)
	if claim() != nil {
		t.Fatal("unrelated dispatch executable")
	}
	// Neither the parent relationship nor a lawful delegation grants a read.
	if err = commit(func(tx pgx.Tx) error { return scheduler.Allowed(ctx, tx, lead.Owner, read) }); !errors.Is(err, governance.Forbidden) {
		t.Fatal("supervisor gained read")
	}
	execute := func(task collaboration.Task, allow bool) {
		t.Helper()
		b, ok := claim().(scheduler.Batch)
		if !ok {
			t.Fatal("existing task was not claimable")
		}
		check(db.QueryRow(ctx, "SELECT 1 FROM collaboration_current_tasks WHERE id=$1 AND batch_id=$2 AND owner=$3 AND NOT paused", task.ID, b.ID, worker).Scan(nil))
		rows, err := ids.Receipts(ctx, oit.Request{Agent: worker, Ledgers: []string{"east"}, Sessions: map[string]string{"east": token}}, b.Task)
		report := scheduler.Request{ID: b.ID, Attempt: b.Attempt, Action: "done"}
		if allow {
			check(err)
			if len(rows) != 1 || rows[0] != (oit.Receipt{Source: oit.Identity{Ledger: "east", Operator: "worker"}, Number: "AB-1", NativeAmount: oittest.ReceiptAmount(t, "east", east)}) {
				t.Fatal("worker read mismatch")
			}
		} else {
			if !errors.Is(err, oit.ErrDenied) || len(rows) != 0 {
				t.Fatal("source revocation ignored")
			}
			report.Action = "denied"
			report.Progress = "source denied"
		}
		run(worker, report)
		check(db.QueryRow(ctx, "SELECT 1 FROM scheduler_batches WHERE id=$1 AND collaboration_id=$2 AND state=$3", b.ID, task.ID, report.Action).Scan(nil))
		t.Logf("worker batch %d %s", b.ID, report.Action)
	}
	execute(attach(root, "manager", "worker", "cross-level", true), true)
	old := attach(lead, "lead", "worker", "existing", true)
	revoked := attach(lead, "lead", "worker", "existing-recheck", true)
	roster.People[3].Superior = "peer"
	check(directory.Refresh(ctx, "east"))
	attach(lead, "lead", "worker", "former", false)
	current := attach(peer, "peer", "worker", "new", true)
	execute(old, true)
	tag, err := east.Exec(ctx, "DELETE FROM isolated.mup_role_priv WHERE role_id='buyer'")
	check(err)
	if tag.RowsAffected() != 1 {
		t.Fatal("expected one source permission")
	}
	execute(revoked, false)
	_, err = ids.Organization(ctx, oit.Request{Agent: worker, Sessions: map[string]string{"east": token}})
	check(err)
	check(commit(func(tx pgx.Tx) error {
		_, err := governance.Assign(ctx, tx, governance.Assignment{Scope: "agent:" + worker, Template: "schedule"})
		return err
	}))
	if claim() != nil {
		t.Fatal("platform revocation ignored")
	}
	var pending int64
	check(db.QueryRow(ctx, `SELECT b.id FROM scheduler_batches b JOIN collaboration_current_tasks t ON b.collaboration_id=t.id
 WHERE t.id=$1 AND b.attempt=0 AND b.state='queued' AND t.owner=$2 AND NOT t.paused`, current.ID, worker).Scan(&pending))
	if run(worker, scheduler.Request{Action: "status", ID: pending}).(scheduler.Batch).Blocked != "permission_denied" {
		t.Fatal("missing current permission block")
	}
}
