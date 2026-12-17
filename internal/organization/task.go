package organization

import (
	"context"
	"errors"
	"time"

	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
)

const runningAttempt = `
 FROM scheduler_batches b JOIN scheduler_plans p USING(agent,plan)
 JOIN org_available a ON a.id=$1
 WHERE b.id=$2 AND b.attempt=$3 AND b.collaboration_id::text=$4
 AND b.state='running' AND b.expires>clock_timestamp() AND b.operation_ref<>'' AND NOT p.cancelled`

// CheckAttempt gates the trusted host's next action or disclosure. It does
// not replace operation-specific approval, authorization or recipient checks.
func (d *Directory) CheckAttempt(ctx context.Context, k freehandhost.TaskAttempt) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return pgx.BeginFunc(ctx, d.db, func(tx pgx.Tx) error {
		resource, err := attemptResource(ctx, tx, k)
		if errors.Is(err, pgx.ErrNoRows) {
			return oit.ErrDenied
		}
		if err != nil {
			return err
		}
		if err = scheduler.Allowed(ctx, tx, k.Agent, scheduler.Permission); err != nil || resource == scheduler.Permission {
			return err
		}
		return scheduler.Allowed(ctx, tx, k.Agent, resource)
	})
}

// RunTask observes committed stops even when Refresh runs in another process.
// Cancel only this invocation, and wait for its native receipt. Never infer
// that a cancelled turn undid an already submitted operation.
func (d *Directory) RunTask(ctx context.Context, runs *freehandhost.TaskRuns, k freehandhost.TaskAttempt, message string) (string, error) {
	if err := d.CheckAttempt(ctx, k); err != nil {
		return "", err
	}
	turn, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	var reply string
	var runErr error
	go func() {
		defer close(done)
		reply, runErr = runs.Run(turn, d.db, k, message)
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-done:
			if runErr != nil {
				return "", runErr
			}
			if err := d.CheckAttempt(ctx, k); err != nil {
				return "", err
			}
			return reply, nil
		case <-tick.C:
			if err := d.CheckAttempt(ctx, k); err != nil {
				cancel()
				<-done
				return "", errors.Join(err, runErr)
			}
		}
	}
}
