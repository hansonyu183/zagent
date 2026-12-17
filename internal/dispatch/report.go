//go:build collaboration

package dispatch

import (
	"context"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
)

// DeliverReport admits one local handoff between authenticated task contexts.
// The trusted host checks the source and limits the summary before calling.
// Keep the callback to a short local handoff, never a network or model call.
// No payload or employee session passes through the platform.
func DeliverReport(ctx context.Context, tx pgx.Tx, from, to Execution, deliver func() error) error {
	// Follow the registered edge, not today's hierarchy. Pin both attempts and
	// task owners through handoff, including a waiting parent's original turn.
	// Resuming a child changes its executor, never its registered recipient.
	var resource string
	err := tx.QueryRow(ctx, `SELECT plan.resource
 FROM collaboration_current_tasks p
 JOIN collaboration_current_tasks c ON c.parent_id=p.id AND c.dispatched_by=p.owner
 JOIN scheduler_batches src ON src.id=c.batch_id AND src.collaboration_id=c.id
 JOIN scheduler_batches dst ON dst.id=p.batch_id AND dst.collaboration_id=p.id
 JOIN scheduler_plans plan ON (plan.agent,plan.plan)=(c.agent,c.plan)
 JOIN oit_bindings sender ON sender.agent=c.owner AND sender.is_primary AND sender.state='active'
 JOIN oit_bindings receiver ON receiver.agent=p.owner AND receiver.is_primary AND receiver.state='active'
 JOIN gov_agents a ON (a.id,a.ledger,a.operator)=(sender.agent,sender.ledger,sender.operator)
 JOIN gov_agents b ON (b.id,b.ledger,b.operator)=(receiver.agent,receiver.ledger,receiver.operator)
 WHERE c.id=$1 AND c.owner=$2 AND `+reportSender+` AND NOT c.paused
 AND src.id=$3 AND src.attempt=$4 AND src.state='running' AND src.expires>clock_timestamp()
 AND p.id=$5 AND p.owner=$6 AND p.transfer_id IS NULL AND NOT p.paused
 AND dst.id=$7 AND dst.attempt=$8 AND (dst.state='waiting' OR (dst.state='running' AND dst.expires>clock_timestamp()))
 FOR SHARE`, from.Task, from.Agent, from.Batch, from.Attempt, to.Task, to.Agent, to.Batch, to.Attempt).Scan(&resource)
	if err == pgx.ErrNoRows {
		return governance.Forbidden
	}
	if err != nil {
		return err
	}
	if resource != scheduler.Permission {
		if err = scheduler.Allowed(ctx, tx, from.Agent, scheduler.Permission); err != nil {
			return err
		}
	}
	if err = scheduler.Allowed(ctx, tx, from.Agent, resource); err != nil {
		return err
	}
	if err = scheduler.Allowed(ctx, tx, to.Agent, scheduler.Permission); err != nil {
		return err
	}
	return deliver()
}
