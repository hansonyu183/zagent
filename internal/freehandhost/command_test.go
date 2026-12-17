package freehandhost_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestInstalledInbox(t *testing.T) {
	phase := os.Getenv("ZA40_PHASE")
	if phase == "" {
		t.Skip("requires tests.runtime.host")
	}
	ctx := context.Background()
	platform, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer platform.Close()
	private, err := pgxpool.New(ctx, "dbname=inbox")
	if err != nil {
		t.Fatal(err)
	}
	defer private.Close()
	if phase == "cold" {
		if _, err = private.Exec(ctx, freehand.Schema); err != nil {
			t.Fatal(err)
		}
	}
	var completed bool
	inbox := freehand.Inbox{
		DB: private, Command: freehandhost.Command(platform),
		Current: func(context.Context, string, string, string) (freehand.Scope, error) {
			return freehand.Scope{Ledger: "trial", Operator: "manager", Agent: "bot"}, nil
		},
		Observe: func(_ freehand.Scope, _, _ string, p freehand.Progress) {
			if p.Type == "completed" {
				completed = true
			}
		},
	}
	msg := freehand.Message{MessageID: phase, ConversationID: "test", Entry: "chat", Text: phase + "-marker"}
	err = inbox.Deliver(ctx, msg)
	if phase == "pending" {
		if !errors.Is(err, freehand.ErrUnknown) || completed {
			t.Fatal("pending configuration accepted", err)
		}
		return
	}
	if err != nil || !completed {
		t.Fatal("incomplete turn", err)
	}
	reply, err := inbox.Read(ctx, phase, "test")
	if err != nil || reply != map[string]string{"cold": "recorded", "hot": "continued"}[phase] {
		t.Fatal("wrong private result", err)
	}
}
