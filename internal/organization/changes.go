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

func (d *Directory) apply(ctx context.Context, tx pgx.Tx, ledger string, old, now roster) error {
	directory := governance.Directory{Identities: d.ids}
	candidates := make([]governance.Operator, 0, len(now))
	for id := range now {
		candidates = append(candidates, governance.Operator{ID: id})
	}
	if _, err := directory.Sync(ctx, tx, ledger, candidates); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT b.agent,b.operator,b.is_primary,a.owner_id IS NULL,b.state IN ('reserved','active')
 FROM oit_bindings b JOIN gov_agents a ON a.id=b.agent WHERE b.ledger=$1 ORDER BY b.agent`, ledger)
	if err != nil {
		return err
	}
	members, err := pgx.CollectRows(rows, pgx.RowToStructByPos[member])
	if err != nil {
		return err
	}
	for _, m := range members {
		if err := d.change(ctx, tx, ledger, m, old[m.Operator], now); err != nil {
			return err
		}
	}
	return nil
}

func (d *Directory) change(ctx context.Context, tx pgx.Tx, ledger string, m member, previous Person, now roster) error {
	b := oit.Binding{Agent: m.Agent, Identity: oit.Identity{Ledger: ledger, Operator: m.Operator}}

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
	if p.EmployeeStopped && !previous.EmployeeStopped {
		if err := event(ctx, tx, b, "employee-review"); err != nil {
			return err
		}
	}
	if departed {
		return d.depart(ctx, tx, b, previous.ConfirmedDeparture)
	}
	if p.available() {
		if !p.Top && !now[p.Superior].available() {
			if err := event(ctx, tx, b, "unknown-superior"); err != nil {
				return err
			}
		}
		if previous.Operator != "" && (previous.Department != p.Department || previous.Top != p.Top || previous.Superior != p.Superior) {
			if err := event(ctx, tx, b, "transfer"); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *Directory) depart(ctx context.Context, tx pgx.Tx, b oit.Binding, already bool) error {
	if !already {
		if err := event(ctx, tx, b, "handover"); err != nil {
			return err
		}
	}
	rows, err := tx.Query(ctx, "SELECT id FROM gov_agents WHERE (id=$1 OR owner_id=$1) AND enabled ORDER BY id FOR UPDATE", b.Agent)
	if err != nil {
		return err
	}
	agents, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	directory := governance.Directory{Identities: d.ids}
	for _, id := range agents {
		enabled := false
		if _, err = directory.Activate(ctx, tx, governance.Activation{Agent: id, Enabled: &enabled}); err != nil {
			return err
		}
		if id == b.Agent {
			continue
		}
		if err = event(ctx, tx, oit.Binding{Agent: id, Identity: b.Identity}, "owner-left"); err != nil {
			return err
		}
	}
	return nil
}
