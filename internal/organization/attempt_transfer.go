//go:build collaboration && transfer

package organization

import (
	"context"

	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/jackc/pgx/v5"
)

// ResumeTransfer alone releases a clean checkpoint. After claim, accepted_attempt
// is gone. Match the locked batch to the current transfer even on a return trip.
// #133's scheduler.checkExecution is private to the queue.
func attemptResource(ctx context.Context, tx pgx.Tx, k freehandhost.TaskAttempt) (string, error) {
	var resource string
	err := tx.QueryRow(ctx, available+`SELECT p.resource`+runningAttempt+`
 AND coalesce(b.executor,b.agent)=$1
 AND (b.executor IS NULL)=(b.execution_transfer IS NULL)
 AND EXISTS (
   SELECT FROM collaboration_current_tasks t
   WHERE t.batch_id=b.id AND t.id=b.collaboration_id AND t.owner=$1 AND NOT t.paused
   AND t.transfer_id IS NOT DISTINCT FROM b.execution_transfer FOR SHARE)
 AND (b.executor IS NULL OR EXISTS (
   SELECT FROM gov_agents a JOIN oit_bindings i
   ON (i.agent,i.ledger,i.operator)=(a.id,a.ledger,a.operator)
   WHERE a.id=b.executor AND i.is_primary AND i.state='active' FOR SHARE))
 FOR SHARE OF b`, k.Agent, k.BatchID, k.Attempt, k.TaskID).Scan(&resource)
	return resource, err
}
