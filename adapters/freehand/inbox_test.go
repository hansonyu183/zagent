package freehand_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Only the isolated harness supplies the container and private database.
func TestInbox(t *testing.T) {
	box := os.Getenv("ZA40_INBOX_BOX")
	if box == "" {
		t.Skip("run tests.freehand.inbox")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	scope := freehand.Scope{Ledger: "trial", Operator: "worker", Agent: "alice"}
	calls := 0
	lose := false
	m := freehand.Message{MessageID: "m1", ConversationID: "c1", Entry: "chat", Text: "first-local-marker"}
	check := func(err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("got %v want %v", err, want)
		}
	}
	b := freehand.Inbox{DB: db}
	b.Current = func(_ context.Context, purpose, id, conv string) (freehand.Scope, error) {
		if purpose != "deliver" && purpose != "read" {
			t.Fatal("unexpected purpose")
		}
		return scope, nil
	}
	b.Command = func(ctx context.Context, agent string) *exec.Cmd {
		calls++
		if calls != 1 || agent != "alice" {
			t.Fatal("extra invocation or wrong target")
		}
		var n int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM freehand_messages WHERE reply IS NULL").Scan(&n); err != nil || n != 1 {
			t.Fatal("claim not independently visible", err)
		}
		check(b.Deliver(ctx, m), freehand.ErrUnknown) // repeat while the original claim is pending
		run := "python /tmp/capture.py python -I /opt/freehand-runtime.py"
		if lose {
			run += " >/dev/null"
		}
		return exec.CommandContext(ctx, "docker", "exec", "-i", box, "sh", "-c", run)
	}
	read := func(id string) {
		t.Helper()
		r, err := b.Read(ctx, id, "c1")
		if err != nil || r != "recorded" {
			t.Fatal("missing private reply", err)
		}
	}
	switch os.Getenv("ZA40_INBOX_PHASE") {
	case "first":
		_, err = db.Exec(ctx, freehand.Schema)
		check(err, nil)
		unverified := b
		unverified.Current = nil
		if unverified.Deliver(ctx, m) == nil {
			t.Fatal("missing proof accepted")
		}
		check(b.Deliver(ctx, m), nil)
		check(b.Deliver(ctx, m), nil)
		read("m1")
	case "restart":
		check(b.Deliver(ctx, m), nil)
		read("m1")
		scope.Operator = "other"
		_, err = b.Read(ctx, "m1", "c1")
		check(err, freehand.ErrUnknown)
		scope.Operator = "worker"
		m.Text = "continue-local-marker"
		check(b.Deliver(ctx, m), freehand.ErrConflict)
		m.MessageID = "m2"
		check(b.Deliver(ctx, m), nil)
		read("m2")
	case "lost":
		m.MessageID = "m3"
		m.Text = "lost-result-marker"
		lose = true
		check(b.Deliver(ctx, m), freehand.ErrUnknown)
		check(b.Deliver(ctx, m), freehand.ErrUnknown)
		_, err = b.Read(ctx, "m3", "c1")
		check(err, freehand.ErrUnknown)
		m.MessageID = "m4"
		check(b.Deliver(ctx, m), freehand.ErrUnknown)
	default:
		t.Fatal("missing phase")
	}
	if calls != 1 {
		t.Fatal("missing execution")
	}
}
