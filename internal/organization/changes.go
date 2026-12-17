package organization

import (
	"context"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5"
)

func event(ctx context.Context, tx pgx.Tx, b oit.Binding, action string) error {
	_, err := tx.Exec(ctx, `INSERT INTO org_events(ledger,operator,agent,action)
 VALUES($1,$2,$3,$4)`, b.Ledger, b.Operator, b.Agent, action)
	return err
}

type member struct {
	Agent, Operator        string
	Primary, User, CanStop bool
}

func (d *Directory) apply(ctx context.Context, tx pgx.Tx, ledger string, old, now roster) (any, error) {
	directory := governance.Directory{Identities: d.ids}
	candidates := make([]governance.Operator, 0, len(now))
	for id := range now {
		candidates = append(candidates, governance.Operator{ID: id})
	}
	result, err := directory.Sync(ctx, tx, ledger, candidates)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT b.agent,b.operator,b.is_primary,a.owner_id IS NULL,b.state IN ('reserved','active')
 FROM oit_bindings b JOIN gov_agents a ON a.id=b.agent WHERE b.ledger=$1 ORDER BY b.agent`, ledger)
	if err != nil {
		return nil, err
	}
	members, err := pgx.CollectRows(rows, pgx.RowToStructByPos[member])
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		if err := change(ctx, tx, ledger, m, old, now); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func change(ctx context.Context, tx pgx.Tx, ledger string, m member, old, now roster) error {
	b := oit.Binding{Agent: m.Agent, Identity: oit.Identity{Ledger: ledger, Operator: m.Operator}}

	previous := old[m.Operator]
	p, ok := now[m.Operator]
	if !ok {
		// Preserve the last relation for change detection, never for dispatch.
		if previous.State != missing {
			if err := event(ctx, tx, b, "missing"); err != nil {
				return err
			}
		}
		previous.State = missing
		now[m.Operator] = previous
		return nil
	}
	departed := m.Primary && m.User && p.ConfirmedDeparture
	if m.CanStop && (p.State == Disabled || departed) {
		if err := oit.DisableIn(ctx, tx, b); err != nil {
			return err
		}
		if err := event(ctx, tx, b, "disable-binding"); err != nil {
			return err
		}
	}
	if !m.Primary {
		return nil
	}
	hadProfile := previous.EmployeeKnown || previous.ProfileRetained
	if hadProfile && !p.EmployeeKnown && p.Employee != "" && p.Employee == previous.Employee {
		// Comparison only. Never carry forward a departure or present these
		// fields as a current profile when visibility was lost.
		p.Department, p.Post = previous.Department, previous.Post
		p.ProfileRetained = true
		now[m.Operator] = p
	}
	if departed {
		return depart(ctx, tx, b)
	}
	if p.available() {
		if !p.Top && !now[p.Superior].available() && (previous != p || old[previous.Superior].available()) {
			if err := event(ctx, tx, b, "unknown-superior"); err != nil {
				return err
			}
		}
		// An unavailable employee profile is not a department or job change.
		profileChanged := hadProfile && p.EmployeeKnown &&
			(previous.Department != p.Department || previous.Post != p.Post)
		if previous.Operator != "" && (profileChanged || previous.Top != p.Top || previous.Superior != p.Superior) {
			if err := event(ctx, tx, b, "transfer"); err != nil {
				return err
			}
		}
	}
	return nil
}

func depart(ctx context.Context, tx pgx.Tx, b oit.Binding) error {
	// A temporarily invisible employee row must not start a second handover.
	_, err := tx.Exec(ctx, `INSERT INTO org_events(ledger,operator,agent,action)
 SELECT $1,$2,$3,'handover' WHERE NOT EXISTS (
 SELECT FROM org_events WHERE agent=$3 AND action='handover')`, b.Ledger, b.Operator, b.Agent)
	if err != nil {
		return err
	}
	// Only agents actually disabled by this departure need an owner event.
	_, err = tx.Exec(ctx, `WITH stopped AS (
 UPDATE gov_agents SET enabled=false WHERE (id=$1 OR owner_id=$1) AND enabled
 RETURNING id)
 INSERT INTO org_events(ledger,operator,agent,action)
 SELECT $2,$3,id,'owner-left' FROM stopped WHERE id<>$1`, b.Agent, b.Ledger, b.Operator)
	return err
}
