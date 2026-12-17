package preferences_test

import (
	"context"
	"os"
	"os/exec"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Use real local commands on the fixture writer. Neither shipped process has
// this Inbox or its credentials.
func TestPreferenceFixture(t *testing.T) {
	phase := os.Getenv("ZA44_SEED")
	if phase == "" {
		t.Skip("run tests.runtime.preferences")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if phase == "init" || phase == "history" {
		if _, err = db.Exec(ctx, freehand.Schema); err != nil {
			t.Fatal(err)
		}
		if phase == "history" {
			if _, err = db.Exec(ctx, freehand.HistorySchema); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	scope := freehand.Scope{Ledger: "trial", Operator: "worker", Agent: "alice"}
	inbox := freehand.Inbox{
		DB: db, PersonalMemory: true,
		Current: func(context.Context, string, string, string) (freehand.Scope, error) { return scope, nil },
		Command: func(context.Context, string) *exec.Cmd { t.Fatal("unexpected model invocation"); return nil },
	}
	send := func(id, text string) {
		t.Helper()
		if err := inbox.Deliver(ctx, freehand.Message{Entry: "chat", ConversationID: "test", MessageID: id, Text: "/记忆 " + text}); err != nil {
			t.Fatal(err)
		}
	}
	switch phase {
	case "edit":
		send("one", "记住 格式 表格")
		send("two", "修改 格式 列表")
	case "forget":
		send("three", "忘记 格式")
	case "other":
		scope.Ledger = "west"
		send("four", "记住 语言 英文")
	default:
		t.Fatal("unknown phase")
	}
}
