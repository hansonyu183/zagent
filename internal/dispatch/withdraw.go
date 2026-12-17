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

type target struct {
	Task, Agent string
	Batch       int64
}

// Withdraw fences work before invoking the scheduler's per-batch cancellation.
// The host authenticates actor. On interruption retry the same actor and UUID.
func Withdraw(ctx context.Context, db *pgxpool.Pool, actor, id string) error {
	var jobs []target
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var err error
		jobs, err = fence(ctx, tx, actor, id)
		return err
	})
	if err != nil {
		return err
	}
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

func fence(ctx context.Context, tx pgx.Tx, actor, id string) ([]target, error) {
	var root string
	err := tx.QueryRow(ctx, `SELECT t.id::text FROM collaboration_tasks t
 WHERE t.id=$1 AND t.dispatched_by=$2 AND NOT EXISTS(SELECT FROM recovery_source)
 AND (t.withdrawn_at IS NOT NULL OR EXISTS(SELECT FROM collaboration_current_tasks WHERE id=t.id))
 FOR UPDATE`, id, actor).Scan(&root)
	if err == pgx.ErrNoRows {
		return nil, governance.Forbidden
	}
	if err != nil {
		return nil, err
	}
	// Lock each level before looking for children. A concurrent registration
	// takes a shared lock on its parent. Traverse completed intermediates too.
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
	rows, err := tx.Query(ctx, `SELECT t.id::text,b.agent,b.id FROM collaboration_tasks t
 JOIN collaboration_batches b ON (b.id,b.agent,b.plan,b.occurrence)=(t.batch_id,t.agent,t.plan,t.occurrence)
 WHERE t.id=ANY($1::uuid[]) ORDER BY b.id FOR SHARE OF b`, tree)
	if err != nil {
		return nil, err
	}
	jobs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[target])
	if err != nil {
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
