//go:build !collaboration || !transfer

package scheduler

import (
	"context"

	"github.com/jackc/pgx/v5"
)

func checkExecution(ctx context.Context, tx pgx.Tx, agent, plan, occurrence, id string, _ int64) error {
	return CheckTask(ctx, tx, agent, plan, occurrence, id, false)
}
