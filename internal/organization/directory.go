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
	Employee, Post                 string
	EmployeeKnown                  bool
	ProfileRetained                bool  // historical comparison only, even if both fields were empty
	Top                            bool  // explicitly no superior
	State                          State // operator account only
	Employed                       bool  // Explicitly active employee in the latest OIT response.
	ConfirmedDeparture             bool  // employee stop_flag=Y, applied to a primary user only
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

const Schema = `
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
	if _, err := db.Exec(ctx, Schema); err != nil {
		return nil, err
	}
	return &Directory{db, ids, read}, nil
}

// Run is owned by the trusted host. Connections coalesce while a refresh is running.
func (d *Directory) Run(ctx context.Context, ledger string, connections <-chan struct{}, report func(error)) {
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
		case <-connections:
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

// Serialize fetch and publication per ledger. Never overwrite a good snapshot
// on transport failure or a cycle.
func (d *Directory) Refresh(ctx context.Context, ledger string) error {
	return d.Sync(ctx, ledger, nil)
}

// Sync lets the management host audit a manual refresh in the publication transaction.
func (d *Directory) Sync(ctx context.Context, ledger string, record func(pgx.Tx, any) error) error {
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
		if errors.Is(readErr, oit.ErrDenied) {
			return oit.ErrDenied
		}
		return oit.ErrUnavailable
	}
	result, err := d.apply(ctx, tx, ledger, old, people)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE org_snapshots SET people=$2,checked_at=clock_timestamp() WHERE ledger=$1`, ledger, people); err != nil {
		return err
	}
	if record != nil {
		if err = record(tx, result); err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if err = d.ids.RevokeDisabled(ctx, ledger); err != nil {
		return errors.Join(oit.ErrOffline, err)
	}
	return nil
}
