//go:build collaboration && transfer

package scheduler

import (
	"context"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5"
)

// Transfer identifies the original waiting checkpoint and the latest acceptance.
type Transfer struct {
	Agent, Plan, Occurrence, TaskID, TransferID string
	BatchID                                     int64
	Attempt                                     int
}

// ResumeTransfer is for a trusted host using the authenticated recipient and
// collaboration.LockAcceptedTransfer. It never acts as approval or a claim.
func (s Queue) ResumeTransfer(ctx context.Context, recipient string, t Transfer, lock func(context.Context, pgx.Tx, string, string, string, int64, int) error) error {
	if lock == nil {
		return invalid
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO scheduler_agents(agent) VALUES($1) ON CONFLICT DO NOTHING", recipient); err != nil {
			return err
		}
		// Serialize source plan cancellation with admission on the recipient.
		if _, err := tx.Exec(ctx, "SELECT agent FROM scheduler_agents WHERE agent IN ($1,$2) ORDER BY agent FOR UPDATE", t.Agent, recipient); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT 1 FROM scheduler_batches b JOIN scheduler_plans p USING(agent,plan)
 WHERE (b.agent,b.plan,b.occurrence,b.id,b.attempt,b.collaboration_id) = ($1,$2,$3,$4,$5,$6)
 AND p.resource=$7 AND p.time_target IS NULL FOR UPDATE OF b`, t.Agent, t.Plan, t.Occurrence, t.BatchID, t.Attempt, t.TaskID, Permission).Scan(nil)
		if err == pgx.ErrNoRows {
			return conflict
		}
		if err != nil {
			return err
		}
		if err = lock(ctx, tx, t.TransferID, t.TaskID, recipient, t.BatchID, t.Attempt); err != nil {
			return err
		}
		if err = receiver(ctx, tx, recipient); err != nil {
			return err
		}
		if err = Allowed(ctx, tx, recipient, Permission); err != nil {
			return err
		}
		// The next ordinary claim increments attempt. Until then the old wait
		// cannot be resumed and no running lease exists.
		_, err = tx.Exec(ctx, `UPDATE scheduler_batches SET executor=$2,execution_transfer=$3,state='queued',
 available=clock_timestamp(),container_id=NULL,container_started=NULL WHERE id=$1`, t.BatchID, recipient, t.TransferID)
		return err
	})
}

func receiver(ctx context.Context, tx pgx.Tx, agent string) error {
	err := tx.QueryRow(ctx, `SELECT 1 FROM gov_agents a JOIN oit_bindings i
 ON (i.agent,i.ledger,i.operator)=(a.id,a.ledger,a.operator)
 WHERE a.id=$1 AND i.is_primary AND i.state='active' FOR SHARE`, agent).Scan(nil)
	if err == pgx.ErrNoRows {
		return governance.Forbidden
	}
	return err
}

// After release accepted_attempt disappears. Pin the actual execution to
// this transfer, including when a later handover returns to the same person.
func checkExecution(ctx context.Context, tx pgx.Tx, agent, _, _, id string, batchID int64) error {
	var moved bool
	err := tx.QueryRow(ctx, `SELECT b.executor IS NOT NULL FROM collaboration_current_tasks t
 JOIN scheduler_batches b ON b.id=t.batch_id AND b.collaboration_id=t.id
 WHERE t.id=$1 AND t.owner=$2 AND t.batch_id=$3 AND NOT t.paused
 AND t.transfer_id IS NOT DISTINCT FROM b.execution_transfer FOR SHARE`, id, agent, batchID).Scan(&moved)
	if err == pgx.ErrNoRows {
		return governance.Forbidden
	}
	if err == nil && moved {
		return receiver(ctx, tx, agent)
	}
	return err
}
