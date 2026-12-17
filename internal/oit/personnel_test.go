//go:build collaboration

package oit_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/hansonyu183/zagent/internal/oit"
	org "github.com/hansonyu183/zagent/internal/organization"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Isolated personnel facts only. A stopped employee file is not a stopped
// operator or a confirmed departure. Only the operator cases change OIT data.
type personnelChange struct {
	directory              *org.Directory
	source                 *pgxpool.Pool
	person                 org.Person
	kind, ledger, disabled string
}

func personnelFixture(t *testing.T, ctx context.Context, db *pgxpool.Pool, ids *oit.Service, kind string, open func(string) *pgxpool.Pool) *personnelChange {
	t.Helper()
	c := &personnelChange{kind: kind, ledger: "east", person: org.Person{Operator: "worker", State: org.Active, Top: true}}
	switch kind {
	case "employee":
	case "departure":
		c.disabled = "east"
	case "east", "west":
		c.ledger = kind
		c.disabled = kind
		c.source = open("_" + kind)
	default:
		t.Fatal("unknown personnel case")
	}
	d, err := org.New(ctx, db, ids, func(context.Context, string) (org.Snapshot, error) {
		return org.Snapshot{Ledger: c.ledger, People: []org.Person{c.person}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	c.directory = d
	if err = d.Refresh(ctx, c.ledger); err != nil {
		t.Fatal(err)
	}
	return c
}

// Called by the fault controller only after both network retries are queued.
func (c *personnelChange) apply(ctx context.Context, db *pgxpool.Pool) error {
	action := "disable-binding"
	switch c.kind {
	case "employee":
		c.person.EmployeeStopped = true
		action = "employee-review"
	case "departure":
		c.person.ConfirmedDeparture = true
	default:
		tag, err := c.source.Exec(ctx, "UPDATE isolated.mup_user SET state='X' WHERE user_id='worker' AND state='A'")
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("missing synthetic operator")
		}
		c.person.State = org.Disabled
	}
	err := c.directory.Refresh(ctx, c.ledger)
	if c.disabled != "" {
		// Local stop must commit even though the issuer cannot yet acknowledge.
		if !errors.Is(err, oit.ErrOffline) {
			return fmt.Errorf("expected pending revocation, got %v", err)
		}
	} else if err != nil {
		return err
	}
	return db.QueryRow(ctx, `SELECT 1 FROM gov_agents g JOIN oit_bindings b ON b.agent=g.id
 WHERE g.id='buyer' AND g.enabled=$1 AND b.ledger=$2 AND b.grant_requested
 AND (b.sealed IS NULL)=$3 AND b.state=CASE WHEN $3 THEN 'disabled' ELSE 'active' END
 AND EXISTS(SELECT FROM org_events WHERE agent=g.id AND ledger=b.ledger AND action=$4)
 AND EXISTS(SELECT FROM org_events WHERE agent=g.id AND action='handover')<>$1`,
		c.kind != "departure", c.ledger, c.disabled != "", action).Scan(nil)
}
