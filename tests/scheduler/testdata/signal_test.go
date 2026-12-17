// Compiled in a disposable tree with the task adapter and collaboration registry.
package scheduler

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func taskQueue(t *testing.T) (*pgxpool.Pool, func(error)) {
	if os.Getenv("ZAGENT_QUEUE_TEST") != "1" {
		t.Skip("requires disposable database")
	}
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, "")
	check(err)
	t.Cleanup(db.Close)
	_, err = db.Exec(ctx, governance.Schema+Schema+collaboration.Schema+TaskSchema+`
 INSERT INTO gov_agents(id,department,enabled) VALUES('a','sales',true);
 INSERT INTO gov_templates VALUES('work','{"tool:scheduler":"allow","tool:files":"allow"}');
 INSERT INTO gov_assignments VALUES('agent:a','work');`)
	check(err)
	return db, check
}

func TestSignalTask(t *testing.T) {
	db, check := taskQueue(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	q := Queue{DB: db}
	ref := collaboration.BatchRef{Agent: "a", Plan: "work", Occurrence: "first"}
	_, err := q.run(ctx, ref.Agent, false, Request{Action: "plan", Kind: "event", Plan: ref.Plan, Task: "test", Resource: "tool:files"})
	check(err)
	send := func(register func(pgx.Tx) (string, error)) error {
		return q.SignalTask(ctx, ref.Agent, ref.Plan, ref.Occurrence, register)
	}
	unexpected := func(pgx.Tx) (string, error) { t.Fatal("unexpected registration"); return "", nil }
	for _, rules := range []string{`{"tool:files":"allow"}`, `{"tool:scheduler":"allow"}`} {
		_, err = db.Exec(ctx, "UPDATE gov_templates SET rules=$1 WHERE name='work'", rules)
		check(err)
		if err = send(unexpected); !errors.Is(err, governance.Forbidden) {
			t.Fatal(err)
		}
	}
	_, err = db.Exec(ctx, `UPDATE gov_templates SET rules='{"tool:scheduler":"allow","tool:files":"allow"}'`)
	check(err)
	rejected := errors.New("registration rejected")
	if err = send(func(tx pgx.Tx) (string, error) {
		_, e := collaboration.RegisterTask(ctx, tx, ref)
		if e != nil {
			return "", e
		}
		return "", rejected
	}); !errors.Is(err, rejected) {
		t.Fatal(err)
	}
	if err = send(func(pgx.Tx) (string, error) { return "", nil }); !errors.Is(err, conflict) {
		t.Fatal("unbound batch admitted", err)
	}
	check(db.QueryRow(ctx, "SELECT 1 WHERE NOT EXISTS(SELECT FROM scheduler_batches) AND NOT EXISTS(SELECT FROM collaboration_tasks)").Scan(nil))

	replies := make(chan Reply, 2)
	claim := func() { replies <- q.Handle(ctx, ref.Agent, false, []byte(`{"action":"claim"}`)) }
	var uuid string
	check(send(func(tx pgx.Tx) (string, error) {
		task, e := collaboration.RegisterTask(ctx, tx, ref)
		if e != nil {
			return "", e
		}
		uuid = task.ID
		go claim()
		// Verify the first claim is blocked by this transaction, not just unscheduled.
		for {
			var blocked int
			if e = db.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND $1=ANY(pg_blocking_pids(pid))", tx.Conn().PgConn().PID()).Scan(&blocked); e != nil {
				return "", e
			}
			if blocked == 1 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if e = db.QueryRow(ctx, "SELECT 1 WHERE NOT EXISTS(SELECT FROM scheduler_batches) AND NOT EXISTS(SELECT FROM collaboration_tasks)").Scan(nil); e != nil {
			return "", e
		}
		go claim()
		return task.ID, nil
	}))
	var ids []int64
	for range 2 {
		r := <-replies
		if r.Code != 200 {
			t.Fatal(r)
		}
		if r.Data != nil {
			ids = append(ids, r.Data.(Batch).ID)
		}
	}
	if len(ids) != 1 {
		t.Fatal(ids)
	}
	if err = send(unexpected); !errors.Is(err, conflict) {
		t.Fatal(err)
	}
	check(db.QueryRow(ctx, `SELECT 1 FROM scheduler_batches b JOIN collaboration_current_tasks t ON b.id=t.batch_id
 WHERE b.id=$1 AND b.collaboration_id=t.id AND t.id=$2 AND b.state='running' AND b.attempt=1`, ids[0], uuid).Scan(nil))
}

func TestTimeTask(t *testing.T) {
	db, check := taskQueue(t)
	ctx := context.Background()
	q := Queue{DB: db}
	target := TimeTarget{Ledger: "east", Operator: "worker", Number: "AB-1"}
	check(q.PlanTask(ctx, "a", Request{Plan: "read", Task: "untrusted text", Resource: "tool:files"}, target))
	run := func(r Request) any {
		t.Helper()
		v, err := q.run(ctx, "a", r.Action == "tick", r)
		check(err)
		return v
	}
	tick := Request{Action: "tick"}
	claim := Request{Action: "claim"}
	run(tick)
	pending := func() {
		t.Helper()
		check(db.QueryRow(ctx, `SELECT 1 FROM scheduler_plans WHERE next_at IS NOT NULL
 AND NOT EXISTS(SELECT FROM scheduler_batches) AND NOT EXISTS(SELECT FROM collaboration_tasks)`).Scan(nil))
	}
	pending()
	var uuid string
	q.RegisterTime = func(ctx context.Context, tx pgx.Tx, agent, plan, occurrence string) (string, error) {
		task, err := collaboration.RegisterTask(ctx, tx, collaboration.BatchRef{Agent: agent, Plan: plan, Occurrence: occurrence})
		if err != nil {
			return "", err
		}
		pending()
		if uuid == "" {
			uuid = task.ID
			return "", nil
		}
		uuid = task.ID
		return uuid, nil
	}
	if _, err := q.run(ctx, "a", true, tick); !errors.Is(err, conflict) {
		t.Fatal(err)
	}
	pending()
	run(tick)
	first := run(claim).(Batch)
	current := func(b Batch) TimeClaim {
		t.Helper()
		c, err := q.TimeClaim(ctx, "a", b.ID, b.Attempt)
		check(err)
		if c.TaskID != uuid || c.Target != target || c.Plan != "read" || c.Resource != "tool:files" || c.State != b.State || c.Reference != b.Reference {
			t.Fatal(c)
		}
		return c
	}
	original := current(first)
	run(Request{Action: "network", ID: first.ID, Attempt: first.Attempt})
	if run(claim) != nil {
		t.Fatal("skipped backoff")
	}
	var delay float64
	check(db.QueryRow(ctx, "SELECT extract(epoch FROM available-clock_timestamp()) FROM scheduler_batches WHERE id=$1", first.ID).Scan(&delay))
	time.Sleep(time.Duration(delay * float64(time.Second)))
	run(tick)
	second := run(claim).(Batch)
	if second.ID != first.ID || second.Attempt != 2 || second.State != "running" || second.Reference != "" || current(second) != original {
		t.Fatal(second)
	}
	if _, err := q.TimeClaim(ctx, "a", first.ID, first.Attempt); err == nil {
		t.Fatal("stale handoff")
	}
	// Commit a synthetic receipt once, then lose the response.
	run(Request{Action: "submit", ID: second.ID, Attempt: 2, Reference: uuid})
	_, err := db.Exec(ctx, "CREATE TABLE receipts AS SELECT $1::text AS id", uuid)
	check(err)
	run(Request{Action: "network", ID: second.ID, Attempt: 2})
	third := run(claim).(Batch)
	if third.ID != first.ID || third.Attempt != 3 || third.State != "checking" || current(third).Reference != uuid {
		t.Fatal(third)
	}
	check(db.QueryRow(ctx, "SELECT 1 FROM receipts WHERE id=$1", third.Reference).Scan(nil))
	run(Request{Action: "verified", ID: third.ID, Attempt: 3, Evidence: "receipt"})
	run(tick)
	if run(claim) != nil {
		t.Fatal("duplicate")
	}
}
