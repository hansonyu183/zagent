package scheduler

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// A submit checkpoint must commit before any non-idempotent external action.
// A missing receipt cannot be downgraded to a retryable transport failure.
func report(ctx context.Context, tx pgx.Tx, agent string, l limits, q Request) error {
	var resource, ref, phase, plan, occurrence, taskID string
	var network, model int
	err := tx.QueryRow(ctx, `SELECT b.state,p.resource,b.operation_ref,b.network_count,b.model_count,b.plan,b.occurrence,coalesce(b.collaboration_id::text,'')
 FROM scheduler_batches b JOIN scheduler_plans p USING(agent,plan)
 WHERE coalesce(b.executor,b.agent)=$1 AND id=$2 AND attempt=$3 AND state IN ('running','checking') AND expires>clock_timestamp() FOR UPDATE OF b`, agent, q.ID, q.Attempt).Scan(&phase, &resource, &ref, &network, &model, &plan, &occurrence, &taskID)
	if err == pgx.ErrNoRows {
		return conflict
	}
	if err != nil {
		return err
	}
	if err = Allowed(ctx, tx, agent, resource); err != nil {
		return err
	}
	if taskID != "" {
		if err = checkExecution(ctx, tx, agent, plan, occurrence, taskID, q.ID); err != nil {
			return err
		}
	}
	if phase == "checking" {
		if q.Evidence == "" {
			return invalid
		}
		state := "held"
		switch q.Action {
		case "verified":
			state = "done"
		case "absent":
			state = "queued"
		case "unresolved":
		default:
			return invalid
		}
		return changed(tx.Exec(ctx, `UPDATE scheduler_batches SET state=$2,expires=NULL,evidence=$3,
  operation_ref=CASE WHEN $2='queued' THEN '' ELSE operation_ref END, available=clock_timestamp() WHERE id=$1`, q.ID, state, q.Evidence))
	}
	state := "running"
	delay := 0
	switch q.Action {
	case "progress":
	case "submit":
		if ref != "" || q.Reference == "" {
			return conflict
		}
		ref = q.Reference
	case "done":
		if ref != "" && q.Evidence == "" {
			return invalid
		}
		state = "done"
	case "denied":
		if q.Progress == "" {
			return invalid
		}
		state = "denied"
	case "unknown":
		state = "verify"
	case "wait":
		if ref != "" {
			return conflict
		}
		state = "waiting"
	case "network", "model":
		state = "failed"
		if ref != "" {
			state = "verify"
		} else if q.Action == "network" && network < l.networkLimit {
			network++
			state = "queued"
			delay = l.networkDelay
		} else if q.Action == "model" && model < l.modelLimit {
			model++
			state = "queued"
			delay = l.modelDelay
		}
	default:
		return invalid
	}
	return changed(tx.Exec(ctx, `UPDATE scheduler_batches SET state=$2,
 progress=coalesce(nullif($3,''),progress),operation_ref=$4,evidence=coalesce(nullif($5,''),evidence),
 network_count=$6,model_count=$7,available=clock_timestamp()+$8*interval '1 second',
 expires=CASE WHEN $2='running' THEN clock_timestamp()+$9*interval '1 second' END WHERE id=$1`,
		q.ID, state, q.Progress, ref, q.Evidence, network, model, delay, l.lease))
}

// Only the host adapter consumes an authoritative reply or recheck request.
// Pair the batch ID with the attempt so old replies cannot satisfy a later wait.
func resolve(ctx context.Context, tx pgx.Tx, agent string, q Request) error {
	from, state := "waiting", "queued"
	switch q.Action {
	case "reject":
		state = "denied"
	case "recheck":
		from, state = "held", "verify"
	}
	// A delayed reply can still match the lease after ownership changes.
	// Lock the checkpoint before checking the task, including for rejection.
	var plan, occurrence, taskID string
	err := tx.QueryRow(ctx, `SELECT plan,occurrence,coalesce(collaboration_id::text,'') FROM scheduler_batches
 WHERE coalesce(executor,agent)=$1 AND id=$2 AND attempt=$3 AND state=$4 FOR UPDATE`, agent, q.ID, q.Attempt, from).Scan(&plan, &occurrence, &taskID)
	if err == pgx.ErrNoRows {
		return conflict
	}
	if err != nil {
		return err
	}
	if taskID != "" {
		if err := checkExecution(ctx, tx, agent, plan, occurrence, taskID, q.ID); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE scheduler_batches SET state=$2,available=clock_timestamp(),
 progress=coalesce(nullif($3,''),progress) WHERE id=$1`, q.ID, state, q.Progress)
	return err
}

const cancelTarget = `WHERE (($2::bigint=0 AND agent=$1 AND plan=$3) OR (id=$2 AND (coalesce(executor,agent)=$1 OR ($4 AND agent=$1)))) AND state IN ('queued','running','waiting','verify','checking','held')`

func cancel(ctx context.Context, tx pgx.Tx, agent string, q Request, host bool) error {
	// Ownership can change before the receiver is allowed to run. Check
	// every affected task before cancelling even the first one in the plan.
	if !host {
		rows, err := tx.Query(ctx, `SELECT plan,occurrence,collaboration_id::text,id FROM scheduler_batches `+cancelTarget+
			` AND collaboration_id IS NOT NULL FOR UPDATE`, agent, q.ID, q.Plan, host)
		if err != nil {
			return err
		}
		type task struct {
			Plan, Occurrence, ID string
			BatchID              int64
		}
		tasks, err := pgx.CollectRows(rows, pgx.RowToStructByPos[task])
		if err != nil {
			return err
		}
		for _, t := range tasks {
			if err := checkExecution(ctx, tx, agent, t.Plan, t.Occurrence, t.ID, t.BatchID); err != nil {
				return err
			}
		}
	}
	if q.ID == 0 {
		if err := changed(tx.Exec(ctx, `UPDATE scheduler_plans SET cancelled=true,next_at=NULL
 WHERE agent=$1 AND plan=$2 AND NOT cancelled AND NOT EXISTS(
 SELECT FROM scheduler_batches WHERE agent=$1 AND plan=$2 AND executor IS NOT NULL
 AND state IN ('queued','running','waiting','verify','checking','held'))`, agent, q.Plan)); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE scheduler_batches SET state='cancelled',expires=NULL
 `+cancelTarget, agent, q.ID, q.Plan, host)
	if q.ID != 0 {
		return changed(tag, err)
	}
	return err
}
