package organization_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	org "github.com/hansonyu183/zagent/internal/organization"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestOrganization(t *testing.T) {
	name := os.Getenv("ZA39_DATABASE")
	if name == "" {
		t.Skip("run tests/oit/identity.sh")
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
		{Operator: "worker", State: org.Active, Superior: "lead", Department: "a"},
		{Operator: "watch", State: org.Active, Superior: "top"},
		{Operator: "secondary", State: org.Active, Superior: "lead"},
	}}
	var failure error
	d, err := org.New(ctx, db, identities, func(context.Context, string) (org.Snapshot, error) { return source, failure })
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
	source.People[0].Top = false
	refresh()
	check("boss", "user1", false)
	source.People[0].Top = true
	refresh()
	check("boss", "user1", true)
	check("lead", "robot", false)
	check("boss", "robot", true)
	check("lead", "other", false)
	check("other", "user1", false)
	source.People[0].Superior = "worker"
	source.People[0].Top = false
	if d.Refresh(ctx, "east") == nil {
		t.Fatal("cycle accepted")
	}
	check("boss", "user1", false)
	source.People[0].Superior = ""
	source.People[0].Top = true
	source.People[1].Superior = "unknown"
	refresh()
	check("lead", "user1", false)
	check("boss", "robot", true)
	source.People[1].Superior = "top"
	source.People[2].Superior = "top"
	source.People[2].Department = "b"
	refresh()
	check("lead", "user1", false)
	check("boss", "user1", true)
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
	source.People[2].Superior = "lead"
	source.People[2].Department = "c"
	source.People[4].State = org.Disabled
	refresh()
	check("lead", "user1", true)
	assert("SELECT enabled FROM gov_agents WHERE id='other'")
	assert("SELECT state='active' FROM oit_bindings WHERE agent='other' AND ledger='west'")
	assert("SELECT state='disabled' FROM oit_bindings WHERE agent='other' AND ledger='east'")
	exec("UPDATE org_snapshots SET checked_at=now()-interval '5 minutes'")
	check("boss", "user1", false)
	source.People[1].EmployeeStopped = true
	refresh()
	assert("SELECT state='active' FROM oit_bindings WHERE agent='lead'")
	assert("SELECT count(*)=2 FROM gov_agents WHERE id IN ('robot','lead') AND enabled")
	source.People[1].State = org.Disabled
	refresh()
	check("boss", "user1", false)
	assert("SELECT state='disabled' FROM oit_bindings WHERE agent='lead'")
	assert("SELECT count(*)=2 FROM gov_agents WHERE id IN ('robot','lead') AND enabled")
	assert("SELECT count(*)=0 FROM org_events WHERE action IN ('handover','owner-left')")
	source.People[1].ConfirmedDeparture = true
	refresh()
	assert("SELECT count(*)=2 FROM gov_agents WHERE id IN ('robot','lead') AND NOT enabled")
	assert("SELECT count(*)=1 FROM org_events WHERE agent='lead' AND action='handover'")
	assert("SELECT count(*)=1 FROM org_events WHERE agent='robot' AND action='owner-left'")
	assert("SELECT count(*)=2 FROM org_events WHERE agent='user1' AND action='transfer'")
	assert("SELECT count(*)>0 FROM org_events WHERE agent='user1' AND action='missing'")
	assert("SELECT count(*)>0 FROM org_events WHERE action='cycle'")
	exec("UPDATE oit_bindings SET grant_requested=true WHERE agent='boss'")
	source.People[0].State = org.Disabled
	source.People[2].State = org.Disabled
	if !errors.Is(d.Refresh(ctx, "east"), oit.ErrOffline) {
		t.Fatal("unreported revocation failure")
	}
	assert("SELECT count(*)=2 FROM oit_bindings WHERE agent IN ('user1','boss') AND state='disabled'")
	assert("SELECT count(*)=1 FROM org_events WHERE pending_stop AND agent='boss'")
	exec("UPDATE oit_bindings SET grant_requested=false WHERE agent='boss'")
	refresh()
	assert("SELECT count(*)=0 FROM org_events WHERE pending_stop")
	source.People = append(source.People, org.Person{Operator: "new", State: org.Active, Superior: "top"})
	refresh()
	assert("SELECT count(*)=1 FROM gov_agents WHERE operator='new' AND NOT enabled")
	assert("SELECT count(*)=1 FROM gov_agents WHERE operator='watch' AND owner_id='lead'")
}
