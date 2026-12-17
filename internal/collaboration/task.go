package collaboration

import (
	"context"

	"github.com/hansonyu183/zagent/internal/governance"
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
	return register(ctx, tx, ref, "", ref.Agent)
}

// RegisterChild attaches only a new occurrence. The host supplies the
// authenticated parent owner and the organization directory's CheckDispatch
// for a new cross-Agent delegation. Local decomposition grants no new rights.
func RegisterChild(ctx context.Context, tx pgx.Tx, parent, actor string, ref BatchRef, checkDispatch func(context.Context, string, string) error) (Task, error) {
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM collaboration_current_tasks
 WHERE id=$1 AND owner=$2 AND NOT paused FOR SHARE`, parent, actor).Scan(&id)
	if err != nil {
		return Task{}, deniedIfMissing(err)
	}
	if actor != ref.Agent {
		if checkDispatch == nil {
			return Task{}, governance.Forbidden
		}
		if err := checkDispatch(ctx, actor, ref.Agent); err != nil {
			return Task{}, err
		}
	}
	return register(ctx, tx, ref, id, actor)
}

func register(ctx context.Context, tx pgx.Tx, ref BatchRef, parent, actor string) (Task, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO collaboration_tasks(agent,plan,occurrence,batch_id,owner,parent_id,dispatched_by)
 SELECT b.agent,b.plan,b.occurrence,b.id,b.agent,nullif($4,'')::uuid,$5 FROM collaboration_batches b
 JOIN collaboration_participants p ON p.id=b.agent
 WHERE b.agent=$1 AND b.plan=$2 AND b.occurrence=$3 FOR SHARE
 ON CONFLICT (agent,plan,occurrence) DO NOTHING`, ref.Agent, ref.Plan, ref.Occurrence, parent, actor)
	if err != nil {
		return Task{}, err
	}
	task, err := LockTask(ctx, tx, ref)
	if err != nil || tag.RowsAffected() == 1 {
		return task, err
	}
	// A replay cannot move an existing task to a new tree.
	var same bool
	err = tx.QueryRow(ctx, `SELECT parent_id IS NOT DISTINCT FROM nullif($2,'')::uuid AND dispatched_by=$3
 FROM collaboration_tasks WHERE id=$1`, task.ID, parent, actor).Scan(&same)
	if err != nil {
		return Task{}, err
	}
	if !same {
		return Task{}, governance.Conflict
	}
	return task, nil
}

const currentTask = `SELECT id::text,owner,paused FROM collaboration_current_tasks
 WHERE agent=$1 AND plan=$2 AND occurrence=$3`

func taskFrom(row pgx.Row) (Task, error) {
	var task Task
	if err := row.Scan(&task.ID, &task.Owner, &task.Paused); err != nil {
		return Task{}, deniedIfMissing(err)
	}
	return task, nil
}

// CurrentTask supports the recovery reader's read-only snapshot of a fenced
// authority. This is not a live admission check.
func CurrentTask(ctx context.Context, tx pgx.Tx, ref BatchRef) (Task, error) {
	return taskFrom(tx.QueryRow(ctx, currentTask, ref.Agent, ref.Plan, ref.Occurrence))
}

// LockTask holds the binding through the caller's live admission transaction.
// Compare UUID, owner and pause state before continuing scheduler checks.
func LockTask(ctx context.Context, tx pgx.Tx, ref BatchRef) (Task, error) {
	return taskFrom(tx.QueryRow(ctx, currentTask+" FOR SHARE", ref.Agent, ref.Plan, ref.Occurrence))
}

// PauseTask stops subsequent work without changing pending approvals.
// Releasing a hold requires a separate, verified resumption flow.
func PauseTask(ctx context.Context, tx pgx.Tx, id, owner string) error {
	return change(ctx, tx, `UPDATE collaboration_tasks SET paused=true WHERE id=$1 AND owner=$2`, id, owner)
}
