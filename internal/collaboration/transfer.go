package collaboration

import (
	"context"
	"slices"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5"
)

// TransferSpec is the task portion of an administrator's verified manifest.
// Empty selection moves no tasks. All covers the source's registered live tasks.
type TransferSpec struct {
	ID, From, To string
	All          bool
	Tasks        []string
}

type Manifest struct {
	Tasks, Pending []string
}

// Transfer runs inside the trusted administrator transaction. The caller must
// roll back on error. Never recompute a committed manifest on a retry.
func Transfer(ctx context.Context, tx pgx.Tx, q TransferSpec) (any, error) {
	if q.ID == "" || q.From == q.To || q.All && len(q.Tasks) != 0 {
		return nil, governance.Invalid
	}
	slices.Sort(q.Tasks)
	var out Manifest
	tag, err := tx.Exec(ctx, `INSERT INTO collaboration_transfers(id,spec) VALUES($1,$2)
 ON CONFLICT DO NOTHING`, q.ID, q)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		err = tx.QueryRow(ctx, `SELECT manifest FROM collaboration_transfers WHERE id=$1 AND spec=$2`, q.ID, q).Scan(&out)
		if err == pgx.ErrNoRows {
			return nil, governance.Conflict
		}
		return out, err
	}
	// Serialize with registration and other handovers. A dedicated Agent's
	// manager is not the owner of its tasks.
	tag, err = tx.Exec(ctx, `SELECT id FROM gov_agents WHERE owner_id IS NULL AND
 (id=$1 OR (id=$2 AND enabled)) ORDER BY id FOR UPDATE`, q.From, q.To)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() != 2 {
		return nil, governance.Forbidden
	}
	rows, err := tx.Query(ctx, `SELECT id::text FROM collaboration_current_tasks
 WHERE owner=$1 AND ($2 OR id=ANY($3::uuid[])) ORDER BY id FOR UPDATE`, q.From, q.All, q.Tasks)
	if err != nil {
		return nil, err
	}
	out.Tasks, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if !q.All && len(out.Tasks) != len(q.Tasks) {
		return nil, governance.Conflict
	}
	_, err = tx.Exec(ctx, `UPDATE collaboration_tasks SET owner=$1,transfer_id=$2,accepted_at=NULL,accepted_attempt=NULL
 WHERE id=ANY($3::uuid[])`, q.To, q.ID, out.Tasks)
	if err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `UPDATE collaboration_requests SET responder=$1,transfer_id=$4
 WHERE task_id=ANY($2::uuid[]) AND responder=$3 AND state='pending' RETURNING id::text`, q.To, out.Tasks, q.From, q.ID)
	if err != nil {
		return nil, err
	}
	out.Pending, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, "UPDATE collaboration_transfers SET manifest=$2 WHERE id=$1", q.ID, out)
	return out, err
}

// LockAcceptedTransfer pins the current handover and its accepted checkpoint.
// The scheduler locks the original batch for update and checks permissions,
// results and deduplication in this same transaction before assigning a new turn.
func LockAcceptedTransfer(ctx context.Context, tx pgx.Tx, transfer, task, owner string, batch int64, attempt int) error {
	return deniedIfMissing(tx.QueryRow(ctx, `SELECT 1 FROM collaboration_current_tasks
 WHERE transfer_id=$1 AND id=$2 AND owner=$3 AND batch_id=$4 AND accepted_attempt=$5
 AND NOT paused FOR SHARE`, transfer, task, owner, batch, attempt).Scan(nil))
}
