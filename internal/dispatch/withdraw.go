// Package dispatch coordinates trusted task decisions with the host queue.
package dispatch

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Execution identifies one turn in the trusted host's handle registry.
// Agent is the scheduler executor, not the dispatcher or approver.
type Execution struct {
	Task, Agent string
	Batch       int64
	Attempt     int
}

// Cancellation uses the immutable source key. Only the handle notification
// follows the executor of the current lease.
type withdrawal struct {
	Execution
	Executor *string
}

// Withdraw fences work before invoking the scheduler's per-batch cancellation.
// The host authenticates actor. On interruption retry the same actor and UUID.
func Withdraw(ctx context.Context, db *pgxpool.Pool, actor, id string) error {
	return WithdrawAndNotify(ctx, db, actor, id, nil)
}

// WithdrawAndNotify delivers local stop hints only for committed withdrawals.
// The host must match the entire Execution and tolerate duplicate hints.
// A failed queue cancellation still needs retry, even if a hint was delivered.
func WithdrawAndNotify(ctx context.Context, db *pgxpool.Pool, actor, id string, notify func(Execution)) error {
	var jobs []withdrawal
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var err error
		jobs, err = fence(ctx, tx, actor, id)
		return err
	})
	if err != nil {
		return err
	}
	err = cancelBatches(ctx, db, jobs)
	if notify != nil {
		for _, job := range jobs {
			if job.Attempt > 0 {
				if job.Executor != nil {
					job.Agent = *job.Executor
				}
				notify(job.Execution)
			}
		}
	}
	return err
}

func cancelBatches(ctx context.Context, db *pgxpool.Pool, jobs []withdrawal) error {
	queue := scheduler.Queue{DB: db}
	for _, job := range jobs {
		raw, err := json.Marshal(scheduler.Request{Action: "cancel", ID: job.Batch})
		if err != nil {
			return err
		}
		reply := queue.Handle(ctx, job.Agent, true, raw)
		if reply.Code == 409 {
			// A concurrent completion or retry can win after the fence commits.
			var live bool
			err = db.QueryRow(ctx, "SELECT EXISTS(SELECT FROM collaboration_batches WHERE id=$1 AND agent=$2)", job.Batch, job.Agent).Scan(&live)
			if err != nil {
				return err
			}
			if !live {
				continue
			}
		}
		if reply.Code != 200 {
			return errors.New("withdrawal pending scheduler cancellation")
		}
	}
	return nil
}

func fence(ctx context.Context, tx pgx.Tx, actor, id string) ([]withdrawal, error) {
	var root string
	err := tx.QueryRow(ctx, `SELECT t.id::text FROM collaboration_tasks t
 WHERE t.id=$1 AND t.dispatched_by=$2 AND NOT EXISTS(SELECT FROM recovery_source)
 FOR UPDATE`, id, actor).Scan(&root)
	if err == pgx.ErrNoRows {
		return nil, governance.Forbidden
	}
	if err != nil {
		return nil, err
	}
	// Lock each level before looking for children. A concurrent registration
	// takes a shared lock on its parent. Traverse even a completed root
	// so completion racing the first withdrawal cannot block a retry.
	tree := []string{root}
	for level := tree; len(level) > 0; {
		rows, err := tx.Query(ctx, `SELECT id::text FROM collaboration_tasks WHERE parent_id=ANY($1::uuid[]) ORDER BY id FOR UPDATE`, level)
		if err != nil {
			return nil, err
		}
		level, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, err
		}
		tree = append(tree, level...)
	}
	rows, err := tx.Query(ctx, `SELECT t.id::text,b.agent,b.id,
 CASE WHEN b.state IN ('running','checking') THEN b.attempt ELSE 0 END,`+executorField+`
 FROM collaboration_tasks t
 JOIN collaboration_batches b ON (b.id,b.agent,b.plan,b.occurrence)=(t.batch_id,t.agent,t.plan,t.occurrence)`+executorJoin+`
 WHERE t.id=ANY($1::uuid[]) ORDER BY b.id FOR SHARE`, tree)
	if err != nil {
		return nil, err
	}
	jobs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[withdrawal])
	if err != nil || len(jobs) == 0 {
		return nil, err
	}
	ids := make([]string, len(jobs))
	for i, j := range jobs {
		ids[i] = j.Task
	}
	_, err = tx.Exec(ctx, `UPDATE collaboration_tasks SET withdrawn_at=now()
 WHERE id=ANY($1::uuid[]) AND withdrawn_at IS NULL`, ids)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `UPDATE collaboration_requests
 SET state=CASE WHEN state='pending' THEN 'cancelled' ELSE 'revoked' END,stopped_at=now()
 WHERE task_id=ANY($1::uuid[]) AND state IN ('pending','approved')`, ids)
	return jobs, err
}
