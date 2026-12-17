package organization

import (
	"context"
	"errors"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5"
)

func event(ctx context.Context, tx pgx.Tx, b oit.Binding, action string) error {
	_, err := tx.Exec(ctx, `INSERT INTO org_events(ledger,operator,agent,action,pending_stop)
 VALUES($1,$2,$3,$4,$4='disable-binding')`, b.Ledger, b.Operator, b.Agent, action)
	return err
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
	type member struct {
		Agent, Operator        string
		Primary, User, CanStop bool
	}
	members, err := pgx.CollectRows(rows, pgx.RowToStructByPos[member])
	if err != nil {
		return err
	}
	for _, m := range members {
		b := oit.Binding{Agent: m.Agent, Identity: oit.Identity{Ledger: ledger, Operator: m.Operator}}
		previous := old[m.Operator]
		p, ok := now[m.Operator]
		if !ok {
			// Preserve the last relation for change detection, never for dispatch.
			if previous.State != missing {
				if err = event(ctx, tx, b, "missing"); err != nil {
					return err
				}
			}
			previous.State = missing
			now[m.Operator] = previous
			continue
		}
		departed := m.Primary && m.User && p.ConfirmedDeparture
		if m.CanStop && (p.State == Disabled || departed) {
			if err = event(ctx, tx, b, "disable-binding"); err != nil {
				return err
			}
		}
		if !m.Primary {
			continue
		}
		if p.EmployeeStopped && !previous.EmployeeStopped {
			if err = event(ctx, tx, b, "employee-review"); err != nil {
				return err
			}
		}
		if departed {
			if err = d.depart(ctx, tx, b); err != nil {
				return err
			}
		} else if p.available() {
			if !p.Top && !now[p.Superior].available() {
				if err = event(ctx, tx, b, "unknown-superior"); err != nil {
					return err
				}
			}
			if previous.Operator != "" && (previous.Department != p.Department || previous.Top != p.Top || previous.Superior != p.Superior) {
				if err = event(ctx, tx, b, "transfer"); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (d *Directory) depart(ctx context.Context, tx pgx.Tx, b oit.Binding) error {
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
		action := "handover"
		if id != b.Agent {
			action = "owner-left"
		}
		if err = event(ctx, tx, oit.Binding{Agent: id, Identity: b.Identity}, action); err != nil {
			return err
		}
	}
	return nil
}

// The binding service commits its own denial before remote revocation. Keep
// pending work until that idempotent call has actually succeeded.
func (d *Directory) revoke(ctx context.Context, ledger string) error {
	rows, err := d.db.Query(ctx, "SELECT id,agent,operator FROM org_events WHERE ledger=$1 AND pending_stop ORDER BY id", ledger)
	if err != nil {
		return err
	}
	type pending struct {
		ID              int64
		Agent, Operator string
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pending])
	if err != nil {
		return err
	}
	var failures error
	for _, item := range list {
		b := oit.Binding{Agent: item.Agent, Identity: oit.Identity{Ledger: ledger, Operator: item.Operator}}
		if err = d.ids.Stop(ctx, b, oit.Disabled); err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		if _, err = d.db.Exec(ctx, "UPDATE org_events SET pending_stop=false WHERE id=$1", item.ID); err != nil {
			return err
		}
	}
	return failures
}
