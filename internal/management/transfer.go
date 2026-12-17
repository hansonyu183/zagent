package management

import (
	"context"
	"net/http"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
)

type transferReview struct {
	Spec      collaboration.TransferSpec
	PreviewID string
}

// Internal admin command. Recheck in the transaction that would perform
// the transfer. A match is not proof of backup and never moves a task.
func checkTransfer(ctx context.Context, tx pgx.Tx, q transferReview) (*collaboration.TransferPreview, error) {
	v, err := collaboration.PreviewTransfer(ctx, tx, q.Spec)
	if err != nil {
		return nil, err
	}
	actual := v.(*collaboration.TransferPreview)
	expected := *actual
	expected.Committed = false
	err = tx.QueryRow(ctx, `SELECT 1 FROM management_operations
 WHERE id::text=$1 AND action='POST /preview' AND code=200 AND status=$2`, q.PreviewID, expected.AuditStatus()).Scan(nil)
	if err == pgx.ErrNoRows {
		return nil, governance.Conflict
	}
	return actual, err
}

// Internal only. An explicit acceptance names this transfer and task; a
// management login or a collaboration decision alone cannot release either.
type acceptance struct{ Transfer, Task string }

func (s *service) confirmTransfer(w http.ResponseWriter, r *http.Request) {
	u, ok := s.authenticate(w, r, false)
	if !ok {
		return
	}
	if u.ledger == "" {
		s.record(w, r, u, 403, "")
		return
	}
	if code := u.verify(r.Context()); code != 200 {
		s.record(w, r, u, code, "")
		return
	}
	command(s, u.accept)(w, r, u)
}

// Only a non-business scheduler checkpoint is independently verifiable here.
// Anything with external work or evidence requires its own result reconciler.
func (u session) accept(ctx context.Context, tx pgx.Tx, q acceptance) (any, error) {
	var owner string
	var attempt int
	err := tx.QueryRow(ctx, `SELECT t.owner,b.attempt FROM collaboration_tasks t
 JOIN collaboration_batches b ON (b.id,b.agent,b.plan,b.occurrence)=(t.batch_id,t.agent,t.plan,t.occurrence)
 JOIN gov_agents src ON src.id=t.agent
 JOIN gov_agents dst ON dst.id=t.owner
 JOIN oit_bindings i ON i.agent=dst.id AND i.ledger=dst.ledger AND i.operator=dst.operator
 JOIN oit_agents o ON o.agent=i.agent
 WHERE t.id=$1 AND t.transfer_id=$2 AND t.accepted_at IS NULL AND t.withdrawn_at IS NULL AND NOT t.paused
 AND src.ledger=$3 AND i.ledger=$3 AND i.operator=$4 AND i.is_primary AND i.state='active'
 AND dst.owner_id IS NULL AND o.kind='user'
 AND b.resource=$5 AND b.clean_wait
 FOR UPDATE OF t FOR SHARE OF src,dst,i,o,b`, q.Task, q.Transfer, u.ledger, u.operator, scheduler.Permission).Scan(&owner, &attempt)
	if err == pgx.ErrNoRows {
		return nil, governance.Forbidden
	}
	if err != nil {
		return nil, err
	}
	if err = scheduler.Allowed(ctx, tx, owner, scheduler.Permission); err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, "UPDATE collaboration_tasks SET accepted_at=now(),accepted_attempt=$2 WHERE id=$1", q.Task, attempt)
	return q, err
}
