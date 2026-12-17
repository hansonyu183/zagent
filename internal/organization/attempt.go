//go:build !collaboration || !transfer

package organization

import (
	"context"

	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
)

func attemptResource(ctx context.Context, tx pgx.Tx, k freehandhost.TaskAttempt) (string, error) {
	var plan, occurrence, resource string
	err := tx.QueryRow(ctx, available+`SELECT b.plan,b.occurrence,p.resource`+runningAttempt+`
 AND b.agent=$1`, k.Agent, k.BatchID, k.Attempt, k.TaskID).Scan(&plan, &occurrence, &resource)
	if err != nil {
		return "", err
	}
	return resource, scheduler.CheckTask(ctx, tx, k.Agent, plan, occurrence, k.TaskID, false)
}
