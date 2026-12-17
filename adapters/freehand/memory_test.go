package freehand_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPersonalMemory(t *testing.T) {
	box := os.Getenv("ZA44_MEMORY_BOX")
	if box == "" {
		t.Skip("run tests.freehand.memory")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(ctx, freehand.Schema); err != nil {
		t.Fatal(err)
	}
	owner := freehand.Scope{Ledger: "trial", Operator: "worker", Agent: "alice"}
	current := owner
	runs := 0
	b := freehand.Inbox{DB: db, PersonalMemory: true,
		Current: func(context.Context, string, string, string) (freehand.Scope, error) { return current, nil },
		Command: func(ctx context.Context, agent string) *exec.Cmd {
			runs++
			if agent != owner.Agent {
				t.Fatal("unexpected execution")
			}
			cmd := exec.CommandContext(ctx, "docker", "exec", "-i", box, "python", "/tmp/capture.py", "python", "-I", "/opt/freehand-runtime.py")
			cmd.Stderr = os.Stderr
			return cmd
		}}
	send := func(id, chat, text, want string) {
		t.Helper()
		if err := b.Deliver(ctx, freehand.Message{MessageID: id, ConversationID: chat, Entry: "chat", Text: text}); err != nil {
			t.Fatal(id, err)
		}
		if got, err := b.Read(ctx, id, chat); err != nil || got != want {
			t.Fatal(id, got, err)
		}
	}
	reject := func(id, chat, text string, want error) {
		t.Helper()
		if err := b.Deliver(ctx, freehand.Message{MessageID: id, ConversationID: chat, Entry: "chat", Text: text}); !errors.Is(err, want) {
			t.Fatal(id, err)
		}
	}
	capture := func(want string) {
		t.Helper()
		data, err := exec.CommandContext(ctx, "docker", "exec", box, "cat", "/tmp/request").Output()
		var request map[string]any
		if err != nil || json.Unmarshal(data, &request) != nil || request["model"] != "deepseek-chat" {
			t.Fatal("missing DeepSeek request", err)
		}
		data, err = json.Marshal(request["messages"])
		if err != nil || strings.Contains(string(data), "本人回复偏好") != (want != "") || !strings.Contains(string(data), want) {
			t.Fatal("unexpected model input", err)
		}
	}
	reject("bad", "prefs", "/记忆 记住 格式 fake-secret", freehand.ErrConflict)
	send("a", "prefs", "/记忆 记住 格式 表格", "已记住格式=表格")
	send("b", "prefs", "/记忆 表", "格式=表格")
	current.Agent = "bob"
	send("c", "prefs", "/记忆", "无匹配记忆")
	current = owner
	b.CheckAB = func(context.Context, freehand.Scope, string) error { return nil }
	if err = b.Deliver(ctx, freehand.Message{MessageID: "d", ConversationID: "first", Entry: "business", Text: "one", Context: freehand.References{Document: &freehand.Document{Ledger: owner.Ledger, Type: "AB", Number: "AB-1"}}}); err != nil {
		t.Fatal(err)
	}
	send("lookup", "first", "/记忆", "格式=表格")
	sessions := func(want int) {
		t.Helper()
		ids, err := b.HistorySessions(ctx, owner)
		if err != nil || len(ids) != want {
			t.Fatal("history sessions", len(ids), err)
		}
	}
	sessions(1)
	if _, err = b.CopyAB(ctx, "lookup", "first"); err == nil {
		t.Fatal("local preference receipt reusable")
	}
	held, err := b.CopyAB(ctx, "d", "first")
	if err != nil {
		t.Fatal(err)
	}
	checkAB := b.CheckAB
	b.CheckAB = nil
	if _, err = b.Read(ctx, "lookup", "first"); err == nil {
		t.Fatal("prior source not rechecked")
	}
	b.CheckAB = checkAB
	capture("格式=表格")
	send("e", "prefs", "/记忆 修改 格式 列表", "已修改格式=列表")
	send("a", "prefs", "/记忆 记住 格式 表格", "已记住格式=表格")
	send("f", "second", "two", "recorded")
	capture("格式=列表")
	send("g", "prefs", "/记忆 忘记 格式", "已忘记格式")
	sessions(0)
	if _, err = b.CopyAB(ctx, "d", "first"); err == nil {
		t.Fatal("old preference reusable")
	}
	if _, err = b.SummarizeAB(ctx, held); err == nil {
		t.Fatal("held copy reusable")
	}
	if _, err = b.HandoffAB(ctx, nil, held); err == nil {
		t.Fatal("stale handoff")
	}
	if got, err := b.Read(ctx, "lookup", "first"); err != nil || got != "格式=表格" {
		t.Fatal("original receipt unavailable", err)
	}
	reject("h", "second", "continue", freehand.ErrMemoryChanged)
	send("i", "third", "three", "recorded")
	capture("")
	sessions(1)
	current = freehand.Scope{}
	if _, err = b.Read(ctx, "b", "prefs"); err == nil {
		t.Fatal("revoked read")
	}
	if err = b.Deliver(ctx, freehand.Message{MessageID: "j", ConversationID: "fourth", Entry: "chat", Text: "denied"}); err == nil {
		t.Fatal("revoked delivery")
	}
	if runs != 3 {
		t.Fatal(runs)
	}
}
