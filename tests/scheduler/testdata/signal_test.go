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

func TestSignalTask(t *testing.T) {
	if os.Getenv("ZAGENT_QUEUE_TEST") != "1" {
		t.Skip("requires disposable database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
	exec := func(sql string) { t.Helper(); _, err := db.Exec(ctx, sql); check(err) }
	exec(governance.Schema + Schema + collaboration.Schema + TaskSchema + `
 INSERT INTO gov_agents(id,department,enabled) VALUES('a','sales',true);
 INSERT INTO gov_templates VALUES('work','{"tool:scheduler":"allow","tool:files":"allow"}');
 INSERT INTO gov_assignments VALUES('agent:a','work');`)
	q := Queue{DB: db}
	ref := collaboration.BatchRef{Agent: "a", Plan: "work", Occurrence: "first"}
	_, err = q.run(ctx, ref.Agent, false, Request{Action: "plan", Kind: "event", Plan: ref.Plan, Task: "test", Resource: "tool:files"})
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
	exec(`UPDATE gov_templates SET rules='{"tool:scheduler":"allow","tool:files":"allow"}'`)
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
