//go:build collaboration

package scheduler

import (
	"context"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5"
)

// TaskSchema runs after collaboration.Schema and before the first registration.
// Pin the expected UUID in the durable batch in RegisterTask's transaction.
// Deleting an authority record must never turn the batch back into ordinary work.
const TaskSchema = `
CREATE FUNCTION scheduler_bind_task() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE scheduler_batches SET collaboration_id=NEW.id
 WHERE id=NEW.batch_id AND (agent,plan,occurrence)=(NEW.agent,NEW.plan,NEW.occurrence)
 AND collaboration_id IS NULL;
 IF NOT FOUND THEN RAISE EXCEPTION 'missing or already bound batch'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER scheduler_bind_task AFTER INSERT ON collaboration_tasks
 FOR EACH ROW EXECUTE FUNCTION scheduler_bind_task();
`

// CheckTask requires a live transaction except for the fenced recovery reader.
func CheckTask(ctx context.Context, tx pgx.Tx, agent, plan, occurrence, id string, offline bool) error {
	lookup := collaboration.LockTask
	if offline {
		lookup = collaboration.CurrentTask
	}
	task, err := lookup(ctx, tx, collaboration.BatchRef{Agent: agent, Plan: plan, Occurrence: occurrence})
	if err != nil {
		return err
	}
	if task.ID != id || task.Owner != agent || task.Paused {
		return governance.Forbidden
	}
	return nil
}
