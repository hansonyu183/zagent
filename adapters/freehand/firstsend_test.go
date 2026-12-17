package freehand_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestFirstSend(t *testing.T) {
	path := os.Getenv("ZA40_PREPARED")
	if path == "" {
		t.Skip("run tests.freehand.firstsend")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var messages []json.RawMessage
	if json.Unmarshal(raw, &messages) != nil || len(messages) != 4 {
		t.Fatal("missing Prepare output")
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
	calls := 0
	b := freehand.Inbox{DB: db, Current: func(context.Context, string, string, string) (freehand.Scope, error) {
		return freehand.Scope{Ledger: "trial", Operator: "worker", Agent: "alice"}, nil
	}, Command: func(ctx context.Context, agent string) *exec.Cmd {
		calls++
		if agent != "alice" {
			t.Fatal("wrong target")
		}
		return exec.CommandContext(ctx, "docker", "exec", "-i", os.Getenv("ZA40_INBOX_BOX"), "python", "/tmp/capture.py", "python", "-I", "/opt/freehand-runtime.py")
	}}
	for _, field := range []string{`"operator":"other"`, `"replyTo":"previous"`, `"text":"replacement"`, `"session":"override"`} {
		if b.DeliverPrepared(ctx, append([]byte("{"+field+","), messages[0][1:]...)) == nil {
			t.Fatal("unexpected field accepted")
		}
	}
	ref := bytes.Replace(messages[0], []byte(`"context":{}`), []byte(`"context":{"document":{}}`), 1)
	if b.DeliverPrepared(ctx, ref) == nil {
		t.Fatal("business reference accepted")
	}
	for i, entry := range []string{"chat", "business"} {
		pair := messages[2*i : 2*i+2]
		var original freehand.Message
		if json.Unmarshal(pair[0], &original) != nil || original.Entry != entry || !bytes.Equal(pair[0], pair[1]) {
			t.Fatal("cross-entry retry changed original delivery")
		}
		for _, data := range pair {
			if err := b.DeliverPrepared(ctx, data); err != nil {
				t.Fatal(err)
			}
			if calls != i+1 {
				t.Fatal("unexpected execution count", calls)
			}
		}
		reply, err := b.Read(ctx, original.MessageID, original.ConversationID)
		if err != nil || reply != "recorded" {
			t.Fatal("original ID read failed", err)
		}
	}
}
