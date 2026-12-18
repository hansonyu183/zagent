package oittest

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { Run(m) }

func TestMonitorBatches(t *testing.T) {
	if os.Getenv("ZA48_MONITOR") != "1" {
		t.Skip("isolated monitor only")
	}
	ctx := context.Background()
	database := os.Getenv("ZA39_DATABASE")
	db, err := pgxpool.New(ctx, "dbname="+database)
	must(t, err)
	defer db.Close()
	east, err := pgxpool.New(ctx, "dbname="+database+"_east")
	must(t, err)
	defer east.Close()
	_, err = db.Exec(ctx, governance.Schema+scheduler.Schema+`
 INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES ('boss','a','east','top',true),('clerk','b','east','finance',true);
 INSERT INTO gov_agents(id,department,owner_id,ledger,operator,enabled) VALUES ('robot','a','boss','east','watch',true);
 INSERT INTO gov_templates VALUES ('watch','{"tool:scheduler":"allow","tool:oit":"allow"}'),('read','{"tool:oit":"allow"}');
 INSERT INTO gov_assignments VALUES ('agent:robot','watch'),('agent:clerk','read');`)
	must(t, err)
	ids, err := oit.NewToolService(ctx, db, Server, bytes.Repeat([]byte{7}, 32), CallerKey)
	must(t, err)
	bin := os.Getenv("ZA39_BIN") + "/oit-tools"
	raw, err := exec.Command(bin, "-contracts").Output()
	must(t, err)
	var release struct{ Model string }
	must(t, json.Unmarshal(raw, &release))
	login := func(agent, operator string, kind oit.Kind) map[string]any {
		b := oit.Binding{Agent: agent, Identity: oit.Identity{Ledger: "east", Operator: operator}}
		must(t, ids.Reserve(ctx, b, kind, true))
		v := BrowserLogin(t, release.Model, "east", operator)
		must(t, ids.Connect(ctx, b, v["data"].(map[string]any)["token"].(string)))
		native := LoginAs(t, "east", operator)
		must(t, ids.Authorize(ctx, b, native.Token, native.CSRF))
		return v
	}
	var amount string
	must(t, east.QueryRow(ctx, `SELECT (amount-finish_amount)::text FROM isolated.ebm_bill WHERE dept_id='A,B' AND date_lmt_ebm<'20261217' AND amount>finish_amount AND bill_id=26`).Scan(&amount))
	for _, op := range []string{"watch", "finance"} {
		var page struct {
			Items []struct {
				BillID           int
				DueDate, Balance string
			}
		}
		LoginAs(t, "east", op).call(payableBase+"C/open?afterId=25", &bytes.Buffer{}, &page)
		if len(page.Items) == 0 || page.Items[0].BillID != 26 || page.Items[0].DueDate != "20261216" || page.Items[0].Balance != amount || amount != "37.25" {
			t.Fatal("independent overdue oracle")
		}
	}
	m, r := login("robot", "watch", oit.Dedicated), login("clerk", "finance", oit.User)
	registry, err := pgxpool.New(ctx, "dbname="+database+"_grants")
	must(t, err)
	defer registry.Close()
	offline := func(want bool, expected error) {
		t.Helper()
		ok, err := ids.PayableMatch(ctx, oit.Binding{Agent: "robot", Identity: oit.Identity{Ledger: "east", Operator: "watch"}}, oit.Binding{Agent: "clerk", Identity: oit.Identity{Ledger: "east", Operator: "finance"}}, "20261217")
		if ok != want || err != expected {
			t.Fatal("delegated intersection", ok, err)
		}
	}
	offline(false, oit.ErrOffline)
	for _, client := range []string{"robot", "clerk"} {
		_, err = registry.Exec(ctx, "UPDATE oit_delegation.binding SET allow_payables=true WHERE client=$1", client)
		must(t, err)
		if client == "robot" {
			offline(false, oit.ErrOffline)
		}
	}
	offline(true, nil)
	cmd := exec.Command(bin, "-monitor-online", "robot", "east", "watch", "due", "clerk", "finance")
	cmd.Env = append(os.Environ(), "PGDATABASE="+database, "OIT_URL="+Server)
	in, err := cmd.StdinPipe()
	must(t, err)
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	defer func() { in.Close(); must(t, cmd.Wait()) }()
	responses := json.NewDecoder(out)
	responses.DisallowUnknownFields()
	check := func(b scheduler.Batch, from, to any, want string) {
		t.Helper()
		must(t, json.NewEncoder(in).Encode(map[string]any{"Batch": b, "Day": "20261217", "Monitor": from, "Recipient": to}))
		var reply struct{ State string }
		must(t, responses.Decode(&reply))
		if reply.State != want {
			t.Fatalf("batch %d got %s want %s", b.ID, reply.State, want)
		}
	}
	run := func(q scheduler.Request) any {
		t.Helper()
		data, err := json.Marshal(q)
		must(t, err)
		v := (scheduler.Queue{DB: db}).Handle(ctx, "robot", q.Action == "tick", data)
		if v.Code != 200 {
			t.Fatalf("%s code %d", q.Action, v.Code)
		}
		return v.Data
	}
	at := time.Now().UTC().Truncate(time.Second).Add(-4 * time.Hour)
	run(scheduler.Request{Action: "plan", Plan: "due", Task: "opaque", Resource: "operation:oit:ebm.pay.DX.bills", At: &at, Period: 3600})
	for range 2 {
		run(scheduler.Request{Action: "tick"})
	}
	for i := range 3 {
		b := run(scheduler.Request{Action: "claim"}).(scheduler.Batch)
		if !b.Scheduled.Equal(at.Add(time.Duration(i) * time.Hour)) {
			t.Fatal("wrong catch-up time")
		}
		if i == 0 {
			stale := b
			stale.Attempt++
			check(stale, m, r, "denied")
			check(b, r, m, "denied")
		}
		if i == 1 {
			checkPlan := func(want string) {
				c := exec.Command(bin, "-payable-monitor", "robot", "east", "watch", "due", "clerk", "finance")
				c.Env = append(os.Environ(), "PGDATABASE="+database, "OIT_URL="+Server, "OIT_DELEGATION_KEY="+CallerKey, "ZAGENT_OIT_SEAL_KEY="+strings.Repeat("07", 32), "ZAGENT_LEDGER_TIMEZONE=Asia/Shanghai")
				raw, err := json.Marshal(b)
				must(t, err)
				c.Stdin = bytes.NewReader(raw)
				out, err := c.Output()
				must(t, err)
				var resp struct{ State string }
				must(t, json.Unmarshal(out, &resp))
				if resp.State != want {
					t.Fatal("delegated lease", resp.State, want)
				}
			}
			checkPlan("denied")
			_, err = db.Exec(ctx, `INSERT INTO org_snapshots(ledger,checked_at,people) VALUES('east',now(),'{"watch":{"State":"active"},"finance":{"State":"active","Employee":"E"}}')`)
			must(t, err)
			checkPlan("denied")
			_, err = db.Exec(ctx, `UPDATE org_snapshots SET people=jsonb_set(people,'{finance,Employed}','true')`)
			must(t, err)
			checkPlan("pending")
		} else {
			check(b, m, r, "pending")
		}
		check(b, m, r, "denied")
		status := run(scheduler.Request{Action: "status", ID: b.ID}).(scheduler.Batch)
		if status.State != "waiting" || status.Progress != "awaiting authorization" || status.Reference != "" || status.Evidence != "" {
			t.Fatal("unsafe batch status")
		}
	}
	// Narrow the overlap on the fourth occurrence. Each side still sees
	// a different overdue bill. Neither is sufficient for a reminder.
	_, err = east.Exec(ctx, "UPDATE isolated.ebm_bill SET dept_id='A' WHERE bill_id=26")
	must(t, err)
	offline(false, nil)
	check(run(scheduler.Request{Action: "claim"}).(scheduler.Batch), m, r, "no-match")
	b := run(scheduler.Request{Action: "claim"}).(scheduler.Batch)
	role := os.Getenv("ZA48_REVOKE")
	if role == "" {
		role = "finance"
	}
	tag, err := east.Exec(ctx, "DELETE FROM isolated.mup_role_priv WHERE role_id=$1", role)
	must(t, err)
	offline(false, oit.ErrDenied)
	if tag.RowsAffected() != 1 {
		t.Fatal("expected one synthetic revocation")
	}
	check(b, m, r, "denied")
	if run(scheduler.Request{Action: "status", ID: b.ID}).(scheduler.Batch).State != "running" {
		t.Fatal("revoked batch acknowledged")
	}
	var count int
	must(t, db.QueryRow(ctx, "SELECT count(*) FROM scheduler_batches").Scan(&count))
	if count != 5 {
		t.Fatal("duplicate catch-up")
	}
}
