package organization

import (
	"context"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
)

// CheckReminder binds a trusted host's configured pair to a live #47 lease.
// The free-form task never selects either principal or the operation.
func CheckReminder(ctx context.Context, tx pgx.Tx, monitor, recipient oit.Binding, batch scheduler.Batch, resource string, delegated bool) error {
	var ok bool
	err := tx.QueryRow(ctx, available+`SELECT EXISTS(
 SELECT FROM scheduler_batches b JOIN scheduler_plans p USING(agent,plan)
 JOIN gov_agents m ON m.id=b.agent JOIN gov_agents r ON r.id=$4
 JOIN oit_bindings mb ON (mb.agent,mb.ledger,mb.operator)=(m.id,m.ledger,m.operator)
 JOIN oit_bindings rb ON (rb.agent,rb.ledger,rb.operator)=(r.id,r.ledger,r.operator)
 JOIN oit_agents ma ON ma.agent=m.id AND ma.kind='dedicated'
 JOIN oit_agents ra ON ra.agent=r.id AND ra.kind='user'
 WHERE mb.state='active' AND rb.state='active' AND b.agent=$1 AND b.plan=$2 AND b.id=$3 AND b.attempt=$5 AND b.scheduled=$6
 AND b.state='running' AND b.expires>clock_timestamp() AND b.operation_ref=''
 AND p.resource=$7 AND p.trigger_kind='time' AND NOT p.cancelled
 AND m.owner_id IS NOT NULL AND r.owner_id IS NULL
 AND m.id IN (SELECT id FROM org_available) AND r.id IN (SELECT id FROM org_available)
 AND m.ledger=$8 AND m.operator=$9 AND r.ledger=$8 AND r.operator=$10)`,
		monitor.Agent, batch.Plan, batch.ID, recipient.Agent, batch.Attempt, batch.Scheduled, resource, monitor.Ledger, monitor.Operator, recipient.Operator).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return oit.ErrDenied
	}
	if delegated {
		var people roster
		err := tx.QueryRow(ctx, `SELECT people FROM org_snapshots WHERE ledger=$1 AND problem='' AND checked_at>clock_timestamp()-$2::interval FOR SHARE`, monitor.Ledger, interval).Scan(&people)
		m, r := people[monitor.Operator], people[recipient.Operator]
		if err != nil || !m.available() || m.Employee != "" && !m.Employed || !r.available() || !r.Employed {
			return oit.ErrDenied
		}
	}
	for _, a := range []string{monitor.Agent, recipient.Agent} {
		if scheduler.Allowed(ctx, tx, a, resource) != nil {
			return oit.ErrDenied
		}
	}
	return scheduler.Allowed(ctx, tx, monitor.Agent, scheduler.Permission)
}
