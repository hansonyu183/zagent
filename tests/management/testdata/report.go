// Test-only continuation of the pinned personnel dispatch fixture.
package organization_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/dispatch"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	org "github.com/hansonyu183/zagent/internal/organization"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { oittest.Run(m) }

func TestPersonnelDispatch(t *testing.T) {
	// PERSONNEL SETUP
	take := func(task collaboration.Task) dispatch.Execution {
		t.Helper()
		b := run(task.Owner, scheduler.Request{Action: "claim"}).(scheduler.Batch)
		return dispatch.Execution{Task: task.ID, Agent: task.Owner, Batch: b.ID, Attempt: b.Attempt}
	}
	finish := func(e dispatch.Execution) {
		run(e.Agent, scheduler.Request{Action: "done", ID: e.Batch, Attempt: e.Attempt})
	}
	root := attach(collaboration.Task{}, "manager", "manager", "root", true)
	top := take(root)
	lead := attach(root, "manager", "lead", "split", true)
	mid := take(lead)
	parallel := attach(root, "manager", "peer", "parallel", true)
	peer := take(parallel)
	attach(parallel, "peer", "worker", "unrelated", false)

	type summary struct{ Number, Amount string }
	expected := summary{"AB-1", oittest.ReceiptAmount(t, "east", east)}
	receipts := func(actor, session string) ([]oit.Receipt, error) {
		return ids.Receipts(ctx, oit.Request{Agent: agents[actor], Ledgers: []string{"east"}, Sessions: map[string]string{"east": session}}, expected.Number)
	}
	readOwn := func() summary {
		t.Helper()
		rows, err := receipts("worker", token)
		check(err)
		if len(rows) != 1 || rows[0].Number != expected.Number || rows[0].Source != (oit.Identity{Ledger: "east", Operator: "worker"}) {
			t.Fatal("wrong source")
		}
		return summary{rows[0].Number, rows[0].NativeAmount}
	}
	// Only the host carries the projected result. No Agent receives the source session.
	send := func(from, to dispatch.Execution, value summary, want bool) summary {
		t.Helper()
		var got summary
		err := commit(func(tx pgx.Tx) error {
			return dispatch.DeliverReport(ctx, tx, from, to, func() error { got = value; return nil })
		})
		if want {
			check(err)
			if got != value || got.Amount != expected.Amount {
				t.Fatal("wrong result")
			}
		} else if !errors.Is(err, governance.Forbidden) || got != (summary{}) {
			t.Fatal("unrelated or stopped handoff", err)
		}
		return got
	}
	sub := take(attach(lead, "lead", "worker", "child", true))
	value := readOwn()
	send(sub, top, value, false)
	send(sub, peer, value, false)
	stale := sub
	stale.Attempt++
	send(stale, mid, value, false)
	received := send(sub, mid, value, true)
	finish(sub)
	// The manager reports the total only, without disclosing the order number.
	send(mid, top, summary{Amount: received.Amount}, true)

	direct := take(attach(root, "manager", "worker", "direct", true))
	value = readOwn()
	send(direct, mid, value, false)
	send(direct, top, value, true)
	finish(direct)
	for _, operator := range []string{"manager", "lead", "peer"} {
		if err := commit(func(tx pgx.Tx) error { return scheduler.Allowed(ctx, tx, agents[operator], read) }); !errors.Is(err, governance.Forbidden) {
			t.Fatal("platform grant", err)
		}
		login := oittest.LoginAs(t, "east", operator)
		if rows, err := receipts(operator, login.Token); !errors.Is(err, oit.ErrDenied) || len(rows) != 0 {
			t.Fatal("direct query allowed", err)
		}
	}
	// Revoke after the first hop but before the manager can forward.
	late := take(attach(lead, "lead", "worker", "late", true))
	held := send(late, mid, readOwn(), true)
	finish(late)
	check(dispatch.Withdraw(ctx, db, top.Agent, mid.Task))
	send(mid, top, held, false)
	finish(peer)
	finish(top)
	t.Log("two hops and direct handoff matched the independent API and SQL; unrelated reads, direct queries and late forwarding denied")
}
