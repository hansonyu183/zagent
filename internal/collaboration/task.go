package collaboration

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// BatchRef is the original scheduler occurrence, supplied by the trusted host.
// Batch numbers and lease attempts are local to the scheduler.
type BatchRef struct {
	Agent, Plan, Occurrence string
}

type Task struct {
	ID, Owner string
	Paused    bool
}

// RegisterTask binds one real occurrence on the authoritative platform.
// Retrying the same registration must not reset the owner or pause flag.
func RegisterTask(ctx context.Context, tx pgx.Tx, ref BatchRef) (Task, error) {
	_, err := tx.Exec(ctx, `INSERT INTO collaboration_tasks(agent,plan,occurrence,batch_id,owner)
 SELECT b.agent,b.plan,b.occurrence,b.id,b.agent FROM collaboration_batches b
 JOIN collaboration_participants p ON p.id=b.agent
 WHERE b.agent=$1 AND b.plan=$2 AND b.occurrence=$3 FOR SHARE
 ON CONFLICT (agent,plan,occurrence) DO NOTHING`, ref.Agent, ref.Plan, ref.Occurrence)
	if err != nil {
		return Task{}, err
	}
	return CurrentTask(ctx, tx, ref)
}

// CurrentTask locks the authoritative binding until transaction end. Compare
// the UUID and owner too. This does not check leases or grant execution.
func CurrentTask(ctx context.Context, tx pgx.Tx, ref BatchRef) (Task, error) {
	var task Task
	err := tx.QueryRow(ctx, `SELECT id::text,owner,paused FROM collaboration_current_tasks
 WHERE agent=$1 AND plan=$2 AND occurrence=$3 FOR SHARE`, ref.Agent, ref.Plan, ref.Occurrence).Scan(&task.ID, &task.Owner, &task.Paused)
	return task, deniedIfMissing(err)
}

// PauseTask stops subsequent work without changing pending approvals.
// Releasing a hold requires a separate, verified resumption flow.
func PauseTask(ctx context.Context, tx pgx.Tx, id, owner string) error {
	return change(ctx, tx, `UPDATE collaboration_tasks SET paused=true WHERE id=$1 AND owner=$2`, id, owner)
}
