package organization

import (
	"context"
	"errors"
	"time"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
)

// CheckAttempt gates the trusted host's next action or disclosure. It does
// not replace operation-specific approval, authorization or recipient checks.
func (d *Directory) CheckAttempt(ctx context.Context, agent string, batchID int64, attempt int) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return pgx.BeginFunc(ctx, d.db, func(tx pgx.Tx) error {
		var resource string
		err := tx.QueryRow(ctx, available+`SELECT p.resource
 FROM scheduler_batches b JOIN scheduler_plans p USING(agent,plan)
 JOIN org_available a ON a.id=b.agent
 JOIN gov_agents g ON g.id=b.agent
 JOIN oit_bindings i ON (i.agent,i.ledger,i.operator)=(g.id,g.ledger,g.operator)
 WHERE b.agent=$1 AND b.id=$2 AND b.attempt=$3 AND i.is_primary AND i.state='active'
 AND b.state='running' AND b.expires>clock_timestamp() AND b.operation_ref<>'' AND NOT p.cancelled
 FOR SHARE OF b,p,g,i`, agent, batchID, attempt).Scan(&resource)
		if errors.Is(err, pgx.ErrNoRows) {
			return oit.ErrDenied
		}
		if err != nil {
			return err
		}
		if err = scheduler.Allowed(ctx, tx, agent, scheduler.Permission); err != nil || resource == scheduler.Permission {
			return err
		}
		return scheduler.Allowed(ctx, tx, agent, resource)
	})
}
