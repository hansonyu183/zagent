// Copied only into a temporary tree with the pinned collaboration candidate.
package disclosure

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDisclosure(t *testing.T) {
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pool := func(name string) *pgxpool.Pool {
		db, e := pgxpool.New(ctx, "dbname="+name)
		check(e)
		t.Cleanup(db.Close)
		return db
	}
	platform, source, mail := pool("postgres"), pool("source"), pool("mail")
	employee := oit.Identity{Ledger: "west", Operator: "worker"}
	owner := freehand.Scope{Ledger: "west", Operator: "manager", Agent: "requester"}
	scope := collaboration.Scope{Origin: "本人核对", Purpose: "比对标记", Work: "只提取指定跟进回复的颜色", Data: "west AB-1 conv msg followup", Operation: "历史只读", Expected: "仅颜色，不含原文"}
	phase := os.Getenv("ZA49_PHASE")
	framework := os.Getenv("ZA49_INSTALLED")
	if phase == "stage" {
		_, err := oit.New(ctx, platform, "", nil, nil)
		check(err)
		_, err = platform.Exec(ctx, governance.Schema+scheduler.Schema+collaboration.Schema+scheduler.TaskSchema+`
 INSERT INTO gov_agents(id,department,enabled,ledger,operator) VALUES ('requester','review',true,'west','manager'),('buyer','sales',true,'west','worker');
 INSERT INTO oit_agents VALUES ('requester','user'),('buyer','user');
 INSERT INTO oit_bindings(ledger,operator,agent,is_primary,state) VALUES ('west','worker','buyer',true,'active'),('west','manager','requester',true,'active');
 INSERT INTO gov_templates VALUES ('work','{"tool:scheduler":"allow"}');
 INSERT INTO gov_assignments VALUES ('agent:buyer','work');`)
		check(err)
		_, err = source.Exec(ctx, freehand.Schema+`
 INSERT INTO freehand_messages(ledger,operator_id,message_id,agent,conversation,fingerprint,native_session,turn,reply,ab_number)
 VALUES ('west','worker','msg','buyer','conv','x','native',1,'violet-followup','AB-1')`)
		check(err)
		if framework != "" {
			check(pgx.BeginFunc(ctx, platform, func(tx pgx.Tx) error {
				_, e := tx.Exec(ctx, sandbox.Schema)
				check(e)
				_, e = governance.SaveTemplate(ctx, tx, governance.Template{Name: "runtime", Rules: map[string]string{"tool:shell": "allow"}})
				check(e)
				_, e = governance.Assign(ctx, tx, governance.Assignment{Scope: "agent:" + owner.Agent, Template: "runtime"})
				check(e)
				_, e = governance.SaveKey(ctx, tx, governance.Key{ID: "local", Provider: "script", Account: "test", Secret: "synthetic"})
				check(e)
				_, e = governance.Configure(ctx, tx, governance.Model{Agent: owner.Agent, Key: "local", Model: "probe", Rate: 2})
				check(e)
				_, e = governance.SaveFramework(ctx, tx, governance.FrameworkEdit{Agent: owner.Agent, Framework: framework, Native: json.RawMessage("{}"), Expected: new(int64)})
				return e
			}))
		}
		_, err = mail.Exec(ctx, Schema)
		check(err)
	}
	b := freehand.Inbox{DB: source, Current: func(ctx context.Context, _, _, _ string) (freehand.Scope, error) {
		return freehandhost.ResolveSelf(ctx, platform, employee)
	}, CheckAB: func(_ context.Context, s freehand.Scope, n string) error {
		if s.Agent != "buyer" || n != "AB-1" || phase == "lost" {
			return governance.Forbidden
		}
		return nil
	}}
	release := HistoryRelease{Source: b, Approved: func(ctx context.Context, tx pgx.Tx, r Route) error {
		got, e := collaboration.Approved(ctx, tx, r.RequestID, r.TaskID, r.Responder.Agent)
		if e != nil {
			return e
		}
		if got != (collaboration.Request{Requester: owner.Agent, Department: "review", Responder: "buyer", TaskID: r.TaskID, Scope: scope}) || r.Recipient != owner || r.MessageID != "msg" || r.Conversation != "conv" {
			return governance.Forbidden
		}
		return nil
	}, Field: func(_ Route, text string) (string, error) {
		value, ok := strings.CutSuffix(text, "-followup")
		if !ok || (value != "violet" && value != "green") {
			return "", governance.Forbidden
		}
		return value, nil
	}}
	d, err := New(platform, mail, release)
	check(err)
	id := os.Getenv("ZA49_ID")
	if framework == "" {
		// Simulate only the native protocol. The second case exits after consuming
		// the field but before emitting any terminal receipt.
		d.command = func(ctx context.Context, agent string) *exec.Cmd {
			if agent != owner.Agent {
				t.Fatal("wrong agent")
			}
			return exec.CommandContext(ctx, "python3", "-B", "-c", `
import json,os,sys
assert json.loads(sys.stdin.readline()) == {"message":"violet"}
with open(os.environ["ZA49_CALLS"], "a") as out:
    print(os.environ["ZA49_ID"], file=out)
if os.environ["ZA49_PHASE"]=="crash":
    sys.exit(1)
print('{"type":"session","session":"pi"}')
print('{"type":"completed","session":"pi","reply":"private","usage":{}}')
`)
		}
	}
	switch phase {
	case "stage":
		q := scheduler.Queue{DB: platform}
		if q.Handle(ctx, "buyer", false, []byte(`{"action":"plan","plan":"extract","task":"color","kind":"event"}`)).Code != 200 {
			t.Fatal("plan")
		}
		responder, e := freehandhost.ResolveSelf(ctx, platform, employee)
		check(e)
		events := []string{"ok"}
		if framework == "" {
			events = append(events, "crash", "revoked")
		}
		for _, event := range events {
			r := Route{Recipient: owner, Responder: responder, MessageID: "msg", Conversation: "conv"}
			check(q.SignalTask(ctx, "buyer", "extract", event, func(tx pgx.Tx) (string, error) {
				task, e := collaboration.RegisterTask(ctx, tx, collaboration.BatchRef{Agent: "buyer", Plan: "extract", Occurrence: event})
				if e != nil {
					return "", e
				}
				r.TaskID = task.ID
				r.RequestID, e = collaboration.Ask(ctx, tx, owner.Agent, "buyer", task.ID, scope)
				return task.ID, e
			}))
			if framework == "" {
				check(pgx.BeginFunc(ctx, platform, func(tx pgx.Tx) error { return collaboration.Decide(ctx, tx, r.RequestID, employee, "approved") }))
				check(d.Stage(ctx, r))
			} else {
				i := collaboration.Intent{RequestID: r.RequestID, Employee: employee, Action: "approved"}
				check(pgx.BeginFunc(ctx, platform, func(tx pgx.Tx) error {
					var err error
					i.Shown, err = collaboration.Review(ctx, tx, r.RequestID, employee)
					return err
				}))
				key, sign := signer(t)
				proof := sign(i)
				check(pgx.BeginFunc(ctx, platform, func(tx pgx.Tx) error { return collaboration.ApplySignedIntent(ctx, tx, i, key, proof) }))
			}
			check(d.Stage(ctx, r))
		}
	case "installed":
		ready, e := d.Ready(ctx)
		check(e)
		if len(ready) != 1 || ready[0] != id {
			t.Fatal("unexpected queue")
		}
		check(d.Deliver(ctx, id))
	case "discover":
		ready, e := d.Ready(ctx)
		check(e)
		if len(ready) != 3 {
			t.Fatal("lost staged work")
		}
	case "deliver":
		if e := d.Deliver(ctx, id); e != nil && !errors.Is(e, freehand.ErrUnknown) {
			t.Fatal(e)
		}
	case "replay":
		check(d.Deliver(ctx, id))
	case "receipt":
		check(d.Receipt(ctx, id))
	case "crash", "retry":
		if !errors.Is(d.Deliver(ctx, id), freehand.ErrUnknown) || !errors.Is(d.Receipt(ctx, id), freehand.ErrUnknown) {
			t.Fatal("missing unknown")
		}
	case "changed":
		// The recipient and approval are still valid, but the approved field drifted.
		_, err = source.Exec(ctx, `UPDATE freehand_messages SET reply='green-followup' WHERE message_id='msg'`)
		check(err)
		var staged Route
		check(mail.QueryRow(ctx, `SELECT route FROM disclosure_outbox WHERE request_id=$1`, id).Scan(&staged))
		if !errors.Is(d.Stage(ctx, staged), freehand.ErrConflict) || !errors.Is(d.Deliver(ctx, id), freehand.ErrConflict) {
			t.Fatal("changed field accepted")
		}
	case "revoke":
		check(pgx.BeginFunc(ctx, platform, func(tx pgx.Tx) error { return collaboration.Revoke(ctx, tx, id, employee) }))
		if !errors.Is(d.Deliver(ctx, id), governance.Forbidden) {
			t.Fatal("revoked")
		}
		ready, e := d.Ready(ctx)
		check(e)
		if len(ready) != 1 || ready[0] != id {
			t.Fatal("claimed work requeued")
		}
	case "lost":
		if d.Receipt(ctx, id) == nil || d.Deliver(ctx, id) == nil {
			t.Fatal("source not checked")
		}
	default:
		t.Fatal("invalid phase")
	}
}
