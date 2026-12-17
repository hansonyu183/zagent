package organization_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	org "github.com/hansonyu183/zagent/internal/organization"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestOrganization(t *testing.T) {
	name := os.Getenv("ZA39_DATABASE")
	if name == "" {
		t.Skip("use a fresh isolated PostgreSQL database as ZA39_DATABASE")
	}
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, "dbname="+name)
	must(err)
	defer db.Close()
	exec := func(sql string) { t.Helper(); _, err := db.Exec(ctx, sql); must(err) }
	exec(governance.Schema)
	identities, err := oit.New(ctx, db, "", nil, nil)
	must(err)
	// Synthetic already verified bindings. No OIT connection is made here.
	exec(`INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES
 ('boss','a','east','top',true),('lead','a','east','lead',true),('user1','a','east','worker',true),('other','a','west','top',true);
 INSERT INTO gov_agents(id,department,owner_id,ledger,operator,enabled) VALUES('robot','a','lead','east','watch',true);
 INSERT INTO oit_agents SELECT id,CASE WHEN owner_id IS NULL THEN 'user' ELSE 'dedicated' END FROM gov_agents;
 INSERT INTO oit_bindings(agent,ledger,operator,is_primary,state) SELECT id,ledger,operator,true,'active' FROM gov_agents;
 INSERT INTO oit_bindings(agent,ledger,operator,is_primary,state) VALUES('other','east','secondary',false,'active')`)
	source := org.Snapshot{Ledger: "east", People: []org.Person{
		{Operator: "top", State: org.Active, Top: true},
		{Operator: "lead", State: org.Active, Superior: "top"},
		{Operator: "worker", State: org.Active, Superior: "lead", Department: "a", Employee: "worker-emp", EmployeeKnown: true},
		{Operator: "watch", State: org.Active, Superior: "top"},
		{Operator: "secondary", State: org.Active, Superior: "lead"},
		{Operator: "new", State: org.Active, Superior: "top"},
	}}
	top, lead, worker, secondary := &source.People[0], &source.People[1], &source.People[2], &source.People[4]
	var failure error
	var cancelRead context.CancelFunc
	d, err := org.New(ctx, db, identities, func(context.Context, string) (org.Snapshot, error) {
		if cancelRead != nil {
			cancelRead()
		}
		return source, failure
	})
	must(err)
	refresh := func() { t.Helper(); must(d.Refresh(ctx, "east")) }
	check := func(a, b string, want bool) {
		t.Helper()
		err := d.CheckDispatch(ctx, a, b)
		if want {
			must(err)
		} else if !errors.Is(err, oit.ErrDenied) {
			t.Fatalf("%s to %s: %v", a, b, err)
		}
	}
	refresh()
	check("boss", "boss", false)
	source.Ledger = "west"
	if d.Refresh(ctx, "east") == nil {
		t.Fatal("wrong ledger")
	}
	check("boss", "user1", false)
	source.Ledger = "east"
	top.Top = false
	refresh()
	check("boss", "user1", false)
	top.Top = true
	refresh()
	check("boss", "user1", true)
	// The organization lock (distinct from the queue lock) must survive
	// the callback until registration commits.
	must(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := org.CheckDispatchIn(tx)(ctx, "boss", "user1"); err != nil {
			return err
		}
		_, err := db.Exec(ctx, "SELECT 1 FROM org_snapshots WHERE ledger='east' FOR UPDATE NOWAIT")
		var conflict *pgconn.PgError
		if !errors.As(err, &conflict) || conflict.Code != "55P03" {
			t.Fatalf("snapshot not pinned: %v", err)
		}
		return nil
	}))
	check("lead", "robot", false)
	check("boss", "robot", true)
	check("lead", "other", false)
	check("other", "user1", false)
	top.Superior = "worker"
	top.Top = false
	if d.Refresh(ctx, "east") == nil {
		t.Fatal("cycle accepted")
	}
	check("boss", "user1", false)
	top.Superior = ""
	top.Top = true
	lead.Superior = "unknown"
	refresh()
	check("lead", "user1", false)
	check("boss", "robot", true)
	lead.Superior = "top"
	worker.EmployeeKnown, worker.Department = false, ""
	refresh()
	worker.EmployeeKnown = true
	worker.Post = "buyer"
	refresh()
	worker.Superior = "top"
	worker.Department = "b"
	refresh()
	check("lead", "user1", false)
	check("boss", "user1", true)
	readCtx, cancel := context.WithCancel(ctx)
	cancelRead = cancel
	if !errors.Is(d.Refresh(readCtx, "east"), oit.ErrUnavailable) {
		t.Fatal("cancelled read not recorded")
	}
	cancel()
	cancelRead = nil
	check("boss", "user1", false)
	refresh()
	failure = errors.New("source unavailable")
	if d.Refresh(ctx, "east") == nil {
		t.Fatal("failed sync accepted")
	}
	check("boss", "user1", false)
	failure = nil
	source.People = source.People[:4]
	refresh()
	source.People = source.People[:2]
	refresh()
	check("boss", "user1", false)
	assert := func(query string) {
		t.Helper()
		var ok bool
		must(db.QueryRow(ctx, query).Scan(&ok))
		if !ok {
			t.Fatal(query)
		}
	}
	assert("SELECT enabled FROM gov_agents WHERE id='user1'")
	source.People = source.People[:5]
	worker.Superior = "lead"
	worker.Department = "c"
	secondary.State = org.Disabled
	refresh()
	check("lead", "user1", true)
	assert("SELECT enabled FROM gov_agents WHERE id='other'")
	assert("SELECT state='active' FROM oit_bindings WHERE agent='other' AND ledger='west'")
	assert("SELECT state='disabled' FROM oit_bindings WHERE agent='other' AND ledger='east'")
	exec("UPDATE org_snapshots SET checked_at=now()-interval '5 minutes'")
	check("boss", "user1", false)
	secondary.ConfirmedDeparture = true
	lead.Employee = "e1" // Employee absent from the authorized projection.
	refresh()
	assert("SELECT state='active' FROM oit_bindings WHERE agent='lead'")
	assert("SELECT count(*)=2 FROM gov_agents WHERE id IN ('robot','lead') AND enabled")
	lead.State = org.Disabled
	refresh()
	check("boss", "user1", false)
	assert("SELECT state='disabled' FROM oit_bindings WHERE agent='lead'")
	assert("SELECT count(*)=2 FROM gov_agents WHERE id IN ('robot','lead') AND enabled")
	assert("SELECT count(*)=0 FROM org_events WHERE action IN ('handover','owner-left')")
	lead.EmployeeKnown = true
	lead.ConfirmedDeparture = true
	refresh()
	lead.EmployeeKnown, lead.ConfirmedDeparture = false, false
	refresh()
	lead.EmployeeKnown, lead.ConfirmedDeparture = true, true
	refresh()
	assert("SELECT count(*)=2 FROM gov_agents WHERE id IN ('robot','lead') AND NOT enabled")
	assert("SELECT count(*)=1 FROM org_events WHERE agent='lead' AND action='handover'")
	assert("SELECT count(*)=1 FROM org_events WHERE agent='robot' AND action='owner-left'")
	assert("SELECT count(*)=3 FROM org_events WHERE agent='user1' AND action='transfer'")
	assert("SELECT count(*)>0 FROM org_events WHERE agent='user1' AND action='missing'")
	assert("SELECT count(*)>0 FROM org_events WHERE action='cycle'")
	exec("UPDATE gov_agents SET enabled=true WHERE id='robot'")
	check("boss", "robot", false)
	exec("UPDATE gov_agents SET owner_id='boss' WHERE id='robot'")
	check("boss", "robot", true)
	source.People = source.People[:6]
	refresh()
	assert("SELECT count(*)=1 FROM gov_agents WHERE operator='new' AND NOT enabled")
	assert("SELECT count(*)=1 FROM gov_agents WHERE operator='watch' AND owner_id='boss'")
	exec("UPDATE oit_bindings SET grant_requested=true WHERE agent='boss'")
	top.State = org.Disabled
	worker.State = org.Disabled
	if !errors.Is(d.Refresh(ctx, "east"), oit.ErrOffline) {
		t.Fatal("unreported revocation failure")
	}
	assert("SELECT count(*)=2 FROM oit_bindings WHERE agent IN ('user1','boss') AND state='disabled'")
	if !errors.Is(d.Refresh(ctx, "east"), oit.ErrOffline) {
		t.Fatal("pending revocation not retried")
	}
	assert("SELECT count(*)=1 FROM oit_bindings WHERE grant_requested AND agent='boss'")
}
