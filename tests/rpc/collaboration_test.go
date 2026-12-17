//go:build collaboration

// Only in the temporary #122 integration tree. No task queue or channel is emulated.
package rpc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { oittest.Run(m) }

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func platform(t *testing.T) (*pgxpool.Pool, *oit.Service) {
	if os.Getenv("ZA39_DATABASE") == "" {
		t.Skip("run tests.rpc.collaboration")
	}
	db, err := pgxpool.New(context.Background(), "")
	check(t, err)
	t.Cleanup(db.Close)
	service, err := oit.New(context.Background(), db, oittest.Server, nil, nil)
	check(t, err)
	return db, service
}

var operators = map[string]string{"alice": "worker", "bob": "manager"}

func TestBindings(t *testing.T) {
	_, service := platform(t)
	for agent, operator := range operators {
		login := oittest.LoginAs(t, "trial", operator)
		binding := oit.Binding{Agent: agent, Identity: oit.Identity{Ledger: "trial", Operator: operator}}
		check(t, service.Connect(context.Background(), binding, login.Token))
	}
}

// Only a single synthetic turn. Never supply an employee identity for a dedicated Agent.
func turn(t *testing.T, db *pgxpool.Pool, agent, message string) string {
	t.Helper()
	cmd := freehandhost.Command(db)(context.Background(), agent)
	if cmd == nil {
		t.Fatal("no installed command", agent)
	}
	raw, err := json.Marshal(map[string]string{"message": message})
	check(t, err)
	cmd.Stdin = bytes.NewReader(append(raw, '\n'))
	out, err := cmd.Output()
	check(t, err)
	var event struct{ Type, Reply string }
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		check(t, dec.Decode(&event))
	}
	if event.Type != "completed" {
		t.Fatal("turn not completed", agent)
	}
	return event.Reply
}

type trial struct {
	id, approver string
	request      collaboration.Request
	revoke       bool
}

func TestHandoff(t *testing.T) {
	db, service := platform(t)
	ctx := context.Background()
	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, db, fn) }
	sessions := map[string]oit.Request{}
	for agent, operator := range operators {
		login := oittest.LoginAs(t, "trial", operator)
		sessions[agent] = oit.Request{Agent: agent, Sessions: map[string]string{"trial": login.Token}}
	}
	// A current session verifies identity only. The fixture directly drives decisions.
	employee := func(user string) oit.Identity {
		id, err := service.Organization(ctx, sessions[user])
		check(t, err)
		return id
	}
	var trials []trial
	for _, pair := range [][3]string{{"alice", "bob", "bob"}, {"bob", "buyer", "alice"}, {"audit", "alice", "alice"}, {"buyer", "audit", "bob"}} {
		for _, mode := range []string{"send", "stop"} {
			from, to := pair[0], pair[1]
			scope := collaboration.Scope{Task: from + "-" + mode, Origin: "synthetic", Purpose: "echo", Work: "ping", Data: "synthetic token", Operation: "text only", Expected: "one pong token for this task"}
			var id string
			check(t, commit(func(tx pgx.Tx) error {
				var err error
				id, err = collaboration.Ask(ctx, tx, from, to, scope)
				return err
			}))
			trials = append(trials, trial{id, pair[2], collaboration.Request{Requester: from, Department: from, Responder: to, Scope: scope}, mode == "stop"})
		}
	}
	// Read in a fresh transaction for each step. No locks span an inference.
	approved := func(tc trial) (collaboration.Request, error) {
		var r collaboration.Request
		err := commit(func(tx pgx.Tx) error {
			var err error
			r, err = collaboration.Approved(ctx, tx, tc.id, tc.request.Scope.Task, tc.request.Responder)
			return err
		})
		if err == nil && r != tc.request {
			t.Fatal("approval scope changed")
		}
		return r, err
	}
	execute := func(tc trial) (string, error) {
		r, err := approved(tc)
		if err != nil {
			return "", err
		}
		return turn(t, db, r.Responder, "collab:"+r.Scope.Task+":work:"+r.Scope.Work), nil
	}
	release := func(tc trial, result string) error {
		r, err := approved(tc)
		if err != nil {
			return err
		}
		if turn(t, db, r.Requester, "collab:"+r.Scope.Task+":return:"+result) != "received" {
			t.Fatal("missing receipt")
		}
		return nil
	}
	for _, tc := range trials {
		if _, err := execute(tc); !errors.Is(err, governance.Forbidden) {
			t.Fatal("pending execution", err)
		}
		if err := release(tc, "withheld"); !errors.Is(err, governance.Forbidden) {
			t.Fatal("pending release", err)
		}
	}
	fmt.Println("pending")
	var resume string
	if _, err := fmt.Scanln(&resume); err != nil || resume != "continue" {
		t.Fatal("missing independent pending check")
	}
	for _, tc := range trials {
		approver := employee(tc.approver)
		check(t, commit(func(tx pgx.Tx) error { return collaboration.Decide(ctx, tx, tc.id, approver, "approved") }))
		result, err := execute(tc)
		check(t, err)
		if result != "pong-"+tc.request.Scope.Task {
			t.Fatal("out-of-scope response")
		}
		if !tc.revoke {
			check(t, release(tc, result))
			continue
		}
		approver = employee(tc.approver)
		check(t, commit(func(tx pgx.Tx) error { return collaboration.Revoke(ctx, tx, tc.id, approver) }))
		if err := release(tc, result); !errors.Is(err, governance.Forbidden) {
			t.Fatal("revoked release", err)
		}
		if _, err := execute(tc); !errors.Is(err, governance.Forbidden) {
			t.Fatal("revoked next step", err)
		}
	}
}
