package scheduler

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
)

// TimeTarget is fixed by the trusted planner. The operation is the plan resource.
type TimeTarget struct{ Ledger, Operator, Number string }

// PlanTask creates a time plan whose occurrences require atomic registration.
func (s Queue) PlanTask(ctx context.Context, agent string, q Request, target TimeTarget) error {
	if q.Kind != "" || strings.TrimSpace(q.Resource) == "" || strings.TrimSpace(target.Ledger) == "" || strings.TrimSpace(target.Operator) == "" || strings.TrimSpace(target.Number) == "" {
		return invalid
	}
	q.Action, q.target = "plan", &target
	_, err := s.run(ctx, agent, true, q)
	return err
}

// TimeClaim is a current snapshot for the trusted host, not permission to
// execute. A checking attempt is strictly for reconciliation.
type TimeClaim struct {
	Plan, Occurrence, TaskID, Resource, State, Reference string
	Target                                               TimeTarget
}

func (s Queue) TimeClaim(ctx context.Context, agent string, id int64, attempt int) (TimeClaim, error) {
	var c TimeClaim
	_, err := s.run(ctx, agent, true, Request{ID: id, Attempt: attempt, handoff: &c})
	if err != nil {
		return TimeClaim{}, err
	}
	return c, nil
}

func handoff(ctx context.Context, tx pgx.Tx, agent string, q Request) error {
	c := q.handoff
	err := tx.QueryRow(ctx, `SELECT b.plan,b.occurrence,b.collaboration_id::text,p.resource,b.state,b.operation_ref,p.time_target
 FROM scheduler_batches b JOIN scheduler_plans p USING(agent,plan)
 WHERE b.agent=$1 AND b.id=$2 AND b.attempt=$3 AND b.state IN ('running','checking')
 AND b.expires>clock_timestamp() AND b.collaboration_id IS NOT NULL AND NOT p.cancelled AND p.time_target IS NOT NULL`,
		agent, q.ID, q.Attempt).Scan(&c.Plan, &c.Occurrence, &c.TaskID, &c.Resource, &c.State, &c.Reference, &c.Target)
	if err != nil {
		return err
	}
	if err = Allowed(ctx, tx, agent, c.Resource); err != nil {
		return err
	}
	return CheckTask(ctx, tx, agent, c.Plan, c.Occurrence, c.TaskID, false)
}
