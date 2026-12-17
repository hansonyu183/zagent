//go:build collaboration

package recovery

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/internal/toolkit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTaskGate(t *testing.T) {
	if os.Getenv("ZA52_TASK_TEST") != "1" {
		t.Skip("requires disposable database")
	}
	ctx := context.Background()
	check, pool := recoveryFixture(t, ctx)
	name := os.Getenv("PGDATABASE")
	src := pool(name)
	exec := func(db *pgxpool.Pool, sql string, args ...any) {
		t.Helper()
		_, err := db.Exec(ctx, sql, args...)
		check(err)
	}
	exec(src, governance.Schema+sandbox.Schema+toolkit.Schema+scheduler.Schema+schema)
	_, err := oit.New(ctx, src, "", nil, nil)
	check(err)
	const policy = `INSERT INTO gov_templates VALUES ('schedule','{"tool:scheduler":"allow"}');
 INSERT INTO gov_assignments VALUES ('agent:buyer','schedule');`
	exec(src, collaboration.Schema+scheduler.TaskSchema+`
 INSERT INTO gov_agents(id,department,enabled) VALUES('buyer','buy',true);`+policy)
	queue := scheduler.Queue{DB: src}
	run := func(q scheduler.Request) any {
		t.Helper()
		raw, e := json.Marshal(q)
		check(e)
		r := queue.Handle(ctx, "buyer", q.Action == "signal" || q.Action == "tick", raw)
		if r.Code != 200 {
			t.Fatalf("%s: %d", q.Action, r.Code)
		}
		return r.Data
	}
	idle := func() {
		t.Helper()
		for _, action := range []string{"tick", "claim"} {
			if v := run(scheduler.Request{Action: action}); v != nil {
				t.Fatalf("unexpected %s: %+v", action, v)
			}
		}
	}
	register := func(plan, event string) collaboration.Task {
		t.Helper()
		run(scheduler.Request{Action: "signal", Plan: plan, Kind: "event", Event: event})
		var task collaboration.Task
		check(pgx.BeginFunc(ctx, src, func(tx pgx.Tx) error {
			var e error
			task, e = collaboration.RegisterTask(ctx, tx, collaboration.BatchRef{Agent: "buyer", Plan: plan, Occurrence: event})
			return e
		}))
		return task
	}
	for _, p := range []string{"pair", "valid", "missing"} {
		run(scheduler.Request{Action: "plan", Plan: p, Kind: "event", Task: "same text"})
	}
	register("valid", "waiting")
	waiting := run(scheduler.Request{Action: "claim"}).(scheduler.Batch)
	run(scheduler.Request{Action: "wait", ID: waiting.ID, Attempt: waiting.Attempt})
	first := register("pair", "first")
	second := register("pair", "second")
	if first.ID == second.ID {
		t.Fatal("same UUID across occurrences")
	}
	valid := register("valid", "first")
	register("missing", "first")
	dir := t.TempDir()
	check((&Service{DB: src}).dump(ctx, dir))
	data, err := os.ReadFile(filepath.Join(dir, "platform.dump"))
	check(err)
	snapshot := fmt.Sprintf("%x", sha256.Sum256(data))

	pause := func(task collaboration.Task) {
		check(pgx.BeginFunc(ctx, src, func(tx pgx.Tx) error { return collaboration.PauseTask(ctx, tx, task.ID, "buyer") }))
	}
	pause(first)
	exec(src, "DELETE FROM collaboration_tasks WHERE plan='missing'")
	if run(scheduler.Request{Action: "tick"}) != true {
		t.Fatal("no eligible wake")
	}
	b := run(scheduler.Request{Action: "claim"}).(scheduler.Batch)
	check(src.QueryRow(ctx, "SELECT 1 FROM scheduler_batches WHERE id=$1 AND collaboration_id=$2 AND attempt=1", b.ID, second.ID).Scan(nil))
	pause(second)
	idle() // An active paused lease must not wake the sandbox either.
	run(scheduler.Request{Action: "wait", ID: b.ID, Attempt: b.Attempt})
	if run(scheduler.Request{Action: "tick"}) != true {
		t.Fatal("valid occurrence blocked")
	}
	// Corrupt the expected UUID after wake. The valid task itself is still active.
	const changeID = "UPDATE scheduler_batches SET collaboration_id=$1 WHERE plan='valid' AND occurrence='first'"
	exec(src, changeID, first.ID)
	idle()
	exec(src, changeID, valid.ID)

	target := "za_restore_" + name
	check(restoreDatabase(ctx, snapshot, dir, target))
	t.Cleanup(func() { exec(src, "DROP DATABASE "+pgx.Identifier{target}.Sanitize()) })
	dst := pool(target)
	release := func(plan string) error { return Reconcile(ctx, target, name, snapshot, "buyer", plan) }
	check(release(""))
	exec(dst, "UPDATE gov_agents SET enabled=true WHERE id='buyer';"+policy)
	for _, plan := range []string{"pair", "missing"} {
		if release(plan) != Conflict {
			t.Fatalf("%s released", plan)
		}
	}
	check(release("valid"))
	check(dst.QueryRow(ctx, `SELECT 1 WHERE (SELECT count(*) FROM scheduler_batches)=2
 AND EXISTS(SELECT FROM scheduler_batches WHERE plan='valid' AND state='waiting' AND attempt=2)
 AND EXISTS(SELECT FROM scheduler_batches WHERE plan='valid' AND state='queued' AND attempt=1 AND collaboration_id=$1)`, valid.ID).Scan(nil))
	queue.DB = dst
	idle() // CurrentTask passed offline, but the restored DB cannot grant a live lease.
	raw, err := json.Marshal(scheduler.Request{Action: "resume", ID: waiting.ID, Attempt: waiting.Attempt})
	check(err)
	if queue.Handle(ctx, "buyer", true, raw).Code != 409 {
		t.Fatal("stale resume")
	}
	check(dst.QueryRow(ctx, "SELECT 1 WHERE NOT EXISTS(SELECT FROM collaboration_tasks)").Scan(nil))
	t.Log("paused and missing bindings refused; waiting retained with new attempt; authority not copied")
}
