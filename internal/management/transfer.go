package management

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
// Empty selection moves no tasks. All covers the source's unfinished scheduler batches.
type TransferSpec struct {
	ID, From, To string
	All          bool
	Tasks        []int64
}

type Manifest struct {
	Tasks []int64
}

type TransferPreview struct {
	Manifest

	digest [sha256.Size]byte
}

// The digest binds the normalized selection and the exact IDs shown to the
// administrator. The same set must still be present when the administrator checks it.
func (p TransferPreview) AuditStatus() string {
	return fmt.Sprintf("preview=%x", p.digest)
}

// PreviewTransfer is for the trusted administrator only. Locks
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

func (q *TransferSpec) plan(ctx context.Context, tx pgx.Tx) (*TransferPreview, error) {
	if q.ID == "" || q.From == q.To || q.All && len(q.Tasks) != 0 {
		return nil, governance.Invalid
	}
	q.Tasks = slices.Clone(q.Tasks)
	slices.Sort(q.Tasks)
	return lockSelection(ctx, tx, *q)
}

func lockSelection(ctx context.Context, tx pgx.Tx, q TransferSpec) (*TransferPreview, error) {
	// Lock both users in a consistent order. A dedicated Agent's
	// manager is not the owner of its tasks.
	tag, err := tx.Exec(ctx, `SELECT id FROM gov_agents WHERE owner_id IS NULL AND
 (id=$1 OR (id=$2 AND enabled)) ORDER BY id FOR UPDATE`, q.From, q.To)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() != 2 {
		return nil, governance.Forbidden
	}
	rows, err := tx.Query(ctx, `SELECT id FROM scheduler_batches
 WHERE agent=$1 AND state NOT IN ('done','denied','cancelled','failed') AND ($2 OR id=ANY($3::bigint[])) ORDER BY id FOR UPDATE`, q.From, q.All, q.Tasks)
	if err != nil {
		return nil, err
	}
	out := new(TransferPreview)
	out.Tasks, err = pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	if !q.All && len(out.Tasks) != len(q.Tasks) {
		return nil, governance.Conflict
	}
	return out, nil
}

type transferReview struct {
	Spec      TransferSpec
	PreviewID string
}

// Internal admin command. Recheck in the transaction that would perform
// the transfer. A match is not proof of backup and never moves a task.
func checkTransfer(ctx context.Context, tx pgx.Tx, q transferReview) (*TransferPreview, error) {
	v, err := PreviewTransfer(ctx, tx, q.Spec)
	if err != nil {
		return nil, err
	}
	actual := v.(*TransferPreview)

	err = tx.QueryRow(ctx, `SELECT 1 FROM management_operations
 WHERE id::text=$1 AND action='POST /preview' AND code=200 AND status=$2`, q.PreviewID, actual.AuditStatus()).Scan(nil)
	if err == pgx.ErrNoRows {
		return nil, governance.Conflict
	}
	return actual, err
}
