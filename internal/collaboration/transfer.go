package collaboration

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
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

type TransferPreview struct {
	Manifest
	Committed bool
	digest    [sha256.Size]byte
}

// The digest binds the normalized selection and the exact IDs shown to the
// administrator. The same set can be compared after a lost commit response.
func (p TransferPreview) AuditStatus() string {
	if p.Committed {
		return fmt.Sprintf("committed=%x", p.digest)
	}
	return fmt.Sprintf("preview=%x", p.digest)
}

// PreviewTransfer is for the same trusted administrator as Transfer. Locks
// expire with this transaction. A preview never reserves an ID or authorizes a move.
func PreviewTransfer(ctx context.Context, tx pgx.Tx, q TransferSpec) (any, error) {
	p, err := q.plan(ctx, tx)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(struct {
		Spec     TransferSpec
		Manifest Manifest
	}{q, p.Manifest})
	if err != nil {
		return nil, err
	}
	p.digest = sha256.Sum256(data)
	return p, nil
}

// Transfer runs inside the trusted administrator transaction. The caller must
// roll back on error. Never recompute a committed manifest on a retry.
func Transfer(ctx context.Context, tx pgx.Tx, q TransferSpec) (any, error) {
	plan, err := q.plan(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := plan.Manifest
	if plan.Committed {
		return out, nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO collaboration_transfers(id,spec,manifest) VALUES($1,$2,$3)`, q.ID, q, out)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `UPDATE collaboration_tasks SET owner=$1,transfer_id=$2,accepted_at=NULL,accepted_attempt=NULL
 WHERE id=ANY($3::uuid[])`, q.To, q.ID, out.Tasks)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `UPDATE collaboration_requests SET responder=$1,transfer_id=$2
 WHERE id=ANY($3::uuid[])`, q.To, q.ID, out.Pending)
	return out, err
}

func (q *TransferSpec) plan(ctx context.Context, tx pgx.Tx) (*TransferPreview, error) {
	if q.ID == "" || q.From == q.To || q.All && len(q.Tasks) != 0 {
		return nil, governance.Invalid
	}
	q.Tasks = slices.Clone(q.Tasks)
	slices.Sort(q.Tasks)
	// Serialize even before a receipt exists. Read it in the next statement
	// so READ COMMITTED sees a concurrent writer's commit after the wait.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('transfer:' || $1::uuid::text,0))`, q.ID); err != nil {
		return nil, err
	}
	var matches bool
	var saved Manifest
	err := tx.QueryRow(ctx, `SELECT spec=$2,manifest FROM collaboration_transfers WHERE id=$1`, q.ID, q).Scan(&matches, &saved)
	if err == pgx.ErrNoRows {
		return lockSelection(ctx, tx, *q)
	}
	if err != nil {
		return nil, err
	}
	if !matches {
		return nil, governance.Conflict
	}
	return &TransferPreview{Manifest: saved, Committed: true}, nil
}

func lockSelection(ctx context.Context, tx pgx.Tx, q TransferSpec) (*TransferPreview, error) {
	// Serialize with registration and other handovers. A dedicated Agent's
	// manager is not the owner of its tasks.
	tag, err := tx.Exec(ctx, `SELECT id FROM gov_agents WHERE owner_id IS NULL AND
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
	out := new(TransferPreview)
	out.Tasks, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if !q.All && len(out.Tasks) != len(q.Tasks) {
		return nil, governance.Conflict
	}
	rows, err = tx.Query(ctx, `SELECT id::text FROM collaboration_requests
 WHERE task_id=ANY($1::uuid[]) AND responder=$2 AND state='pending' ORDER BY id FOR UPDATE`, out.Tasks, q.From)
	if err != nil {
		return nil, err
	}
	out.Pending, err = pgx.CollectRows(rows, pgx.RowTo[string])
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
