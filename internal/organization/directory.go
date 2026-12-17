// Package organization consumes verified personnel records, never department
// hierarchies or owner assignments. No administrator or Agent can submit edges.
package organization

import (
	"context"
	"errors"
	"time"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type State string

const (
	Active   State = "active"
	Disabled State = "disabled" // account only
	missing  State = "missing"  // retained only for comparison
	interval       = 5 * time.Minute
)

type Person struct {
	Operator, Department, Superior string
	Top                            bool  // explicitly no superior
	State                          State // operator account only
	EmployeeStopped                bool  // personnel file flag, never a departure
	ConfirmedDeparture             bool  // separate authoritative personnel fact, not available in oit-go
}

func (p Person) available() bool { return p.State == Active && !p.ConfirmedDeparture }

type Snapshot struct {
	Ledger string
	People []Person
}

// Source is an internal normalization boundary, not an upstream wire format.
type Source func(context.Context, string) (Snapshot, error)
type Directory struct {
	db   *pgxpool.Pool
	ids  *oit.Service
	read Source
}

const schema = `
CREATE TABLE IF NOT EXISTS org_snapshots(
 ledger text PRIMARY KEY, checked_at timestamptz, problem text NOT NULL DEFAULT '',
 people jsonb NOT NULL DEFAULT '{}');
CREATE TABLE IF NOT EXISTS org_events(
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, created_at timestamptz DEFAULT now(),
 ledger text NOT NULL, operator text NOT NULL, agent text NOT NULL, action text NOT NULL);
`

const available = `WITH org_available AS (
 SELECT a.id FROM gov_agents a WHERE a.enabled AND NOT EXISTS (
 SELECT FROM org_events e WHERE e.action='handover' AND e.agent IN (a.id,a.owner_id))) `

func New(ctx context.Context, db *pgxpool.Pool, ids *oit.Service, read Source) (*Directory, error) {
	if read == nil {
		return nil, oit.ErrUnavailable
	}
	if _, err := db.Exec(ctx, schema); err != nil {
		return nil, err
	}
	return &Directory{db, ids, read}, nil
}

// Run is owned by the trusted host. Connection and admin triggers use Refresh directly.
func (d *Directory) Run(ctx context.Context, ledger string, report func(error)) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		if err := d.Refresh(ctx, ledger); err != nil {
			report(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

type roster map[string]Person

func normalize(ledger string, s Snapshot) (roster, string) {
	if s.Ledger != ledger {
		return nil, "wrong-ledger"
	}
	people := roster{}
	for _, p := range s.People {
		if p.Operator == "" || people[p.Operator].Operator != "" || p.Top && p.Superior != "" || p.State != Active && p.State != Disabled {
			return nil, "invalid"
		}
		people[p.Operator] = p
	}
	done := map[string]bool{}
	for op := range people {
		chain := map[string]bool{}
		for id := op; id != "" && !done[id]; id = people[id].Superior {
			if chain[id] {
				return nil, "cycle"
			}
			chain[id] = true
		}
		for id := range chain {
			done[id] = true
		}
	}
	return people, ""
}

// A chain must terminate at an explicit root, even for direct dispatch.
func (r roster) permits(from, to string) bool {
	found := false
	for id := to; id != ""; {
		p := r[id]
		if !p.available() {
			return false
		}
		if id == from && from != to {
			found = true
		}
		if p.Top {
			return found
		}
		id = p.Superior
	}
	return false
}

// CheckDispatch checks only a new edge (including a new subtask). It grants
// no business permissions and must not be rerun to invalidate existing work.
func (d *Directory) CheckDispatch(ctx context.Context, from, to string) error {
	var people roster
	var parent, child string
	err := d.db.QueryRow(ctx, available+`SELECT s.people,a.operator,b.operator FROM org_snapshots s
 JOIN oit_bindings a ON a.ledger=s.ledger AND a.agent=$1 AND a.is_primary AND a.state='active'
 JOIN oit_bindings b ON b.ledger=s.ledger AND b.agent=$2 AND b.is_primary AND b.state='active'
 JOIN org_available ga ON ga.id=a.agent
 JOIN org_available gb ON gb.id=b.agent
 WHERE s.problem='' AND s.checked_at>now()-$3::interval`, from, to, interval).Scan(&people, &parent, &child)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !people.permits(parent, child) {
		return oit.ErrDenied
	}
	return err
}

// Serialize fetch and publication per ledger. Never overwrite a good snapshot
// on transport failure or a cycle, but block dispatch immediately.
func (d *Directory) Refresh(ctx context.Context, ledger string) error {
	if ledger == "" {
		return oit.ErrDenied
	}
	tx, err := d.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var old roster
	err = tx.QueryRow(ctx, `INSERT INTO org_snapshots(ledger) VALUES($1)
 ON CONFLICT(ledger) DO UPDATE SET problem='' RETURNING people`, ledger).Scan(&old)
	if err != nil {
		return err
	}
	snapshot, readErr := d.read(ctx, ledger)
	var people roster
	problem := "unavailable"
	if readErr == nil && ctx.Err() == nil {
		people, problem = normalize(ledger, snapshot)
	}
	if problem != "" {
		// The request may have expired during the read. Use the held ledger
		// lock to persist denial before allowing another refresh.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err = tx.Exec(ctx, "UPDATE org_snapshots SET problem=$2 WHERE ledger=$1", ledger, problem); err != nil {
			return err
		}
		if err = event(ctx, tx, oit.Binding{Identity: oit.Identity{Ledger: ledger}}, problem); err != nil {
			return err
		}
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		return oit.ErrUnavailable
	}
	if err = d.apply(ctx, tx, ledger, old, people); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE org_snapshots SET people=$2,checked_at=clock_timestamp() WHERE ledger=$1`, ledger, people); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	return d.ids.RevokeDisabled(ctx, ledger)
}

// PrepareReminder checks platform availability on both sides of the OIT
// calls. The trusted batch host still owns tool and channel approvals.
func (d *Directory) PrepareReminder(ctx context.Context, monitor, recipient oit.Proof, day string) ([]oit.Payable, error) {
	check := func() error {
		var n int
		if err := d.db.QueryRow(ctx, available+"SELECT count(*) FROM org_available WHERE id IN ($1,$2)", monitor.Agent, recipient.Agent).Scan(&n); err != nil {
			return err
		}
		if n != 2 {
			return oit.ErrDenied
		}
		return nil
	}
	if err := check(); err != nil {
		return nil, err
	}
	rows, err := d.ids.PayableDetails(ctx, monitor, recipient, day)
	if err != nil {
		return nil, err
	}
	if err = check(); err != nil {
		return nil, err
	}
	return rows, nil
}
