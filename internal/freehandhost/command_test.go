package freehandhost_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/principal"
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
	if phase == "pin" {
		cmd := freehandhost.Command(platform)(ctx, "bot")
		if cmd == nil {
			t.Fatal("no command")
		}
		fmt.Println("PINNED")
		if _, err := fmt.Scanln(&phase); err != nil {
			t.Fatal(err)
		}
		var exit *exec.ExitError
		if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 75 {
			t.Fatal("stale command not fenced", err)
		}
		return
	}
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
			if os.Getenv("ZA49_USER") == "1" {
				return freehandhost.ResolveSelf(ctx, platform, principal.Identity{Channel: "trial", Subject: "worker"})
			}
			return freehand.Scope{Channel: "trial", Subject: "manager", Agent: "bot"}, nil
		},
		Observe: func(_ freehand.Scope, _, _ string, p freehand.Progress) {
			if p.Type == "completed" {
				completed = true
			}
		},
	}
	msg := freehand.Message{MessageID: phase, ConversationID: "test", Entry: "chat", Text: phase + "-marker"}
	if phase == "updated" {
		msg.ConversationID = "v2"
		msg.Text = "cold-marker"
	}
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
	reply, err := inbox.Read(ctx, phase, msg.ConversationID)
	if err != nil || reply != map[string]string{"cold": "recorded", "hot": "continued", "updated": "recorded"}[phase] {
		t.Fatal("wrong private result", err)
	}
}
