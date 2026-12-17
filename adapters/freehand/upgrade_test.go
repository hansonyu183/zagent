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

// Frozen text-only Schema from main e620714.
const textSchema = `
CREATE TABLE freehand_messages (
 ledger text NOT NULL, operator_id text NOT NULL, message_id text NOT NULL,
 agent text NOT NULL, conversation text NOT NULL, fingerprint bytea NOT NULL,
 native_session text, reply text,
 PRIMARY KEY (ledger,operator_id,message_id)
);
CREATE UNIQUE INDEX freehand_pending ON freehand_messages(ledger,operator_id,agent,conversation)
 WHERE reply IS NULL;`

func TestInboxUpgrade(t *testing.T) {
	if os.Getenv("ZA40_INBOX_UPGRADE") != "1" {
		t.Skip("requires disposable private PostgreSQL")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	apply := func(sql string) {
		t.Helper()
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	apply(textSchema)
	apply(`INSERT INTO freehand_messages
 SELECT 'trial','worker',id,'alice',conv,sha256(convert_to('chat','UTF8')||decode('00','hex')||convert_to(id,'UTF8')),sid,reply
 FROM (VALUES ('z','c','session','first'),('a','c','session','second'),
 ('lost','pending',NULL,NULL),('stop','cancel','other',NULL)) v(id,conv,sid,reply)`)
	apply(freehand.Schema)
	b := freehand.Inbox{DB: db, Current: func(context.Context, string, string, string) (freehand.Scope, error) {
		return freehand.Scope{Ledger: "trial", Operator: "worker", Agent: "alice"}, nil
	}, Command: func(context.Context, string) *exec.Cmd { t.Fatal("unexpected execution"); return nil }}
	// A new claim must not change the source scope of earlier text replies.
	apply(`INSERT INTO freehand_messages (ledger,operator_id,message_id,agent,conversation,fingerprint,ab_number)
 VALUES ('trial','worker','new','alice','c','x','AB1')`)
	apply(freehand.Schema)
	for _, tc := range []struct {
		id, conv, reply string
		want            error
	}{
		{"z", "c", "first", nil}, {"a", "c", "second", nil}, {"lost", "pending", "", freehand.ErrUnknown}, {"stop", "cancel", "", freehand.ErrCancelled},
	} {
		m := freehand.Message{Entry: "chat", MessageID: tc.id, ConversationID: tc.conv, Text: tc.id}
		if err := b.Deliver(ctx, m); !errors.Is(err, tc.want) {
			t.Fatalf("%s retry: %v", tc.id, err)
		}
		if got, err := b.Read(ctx, tc.id, tc.conv); !errors.Is(err, tc.want) || got != tc.reply {
			t.Fatalf("%s read: %q %v", tc.id, got, err)
		}
	}
	m := freehand.Message{Entry: "chat", MessageID: "a", ConversationID: "c", Text: "changed"}
	if !errors.Is(b.Deliver(ctx, m), freehand.ErrConflict) {
		t.Fatal("changed text accepted")
	}
	for _, conv := range []string{"pending", "cancel"} {
		m.MessageID, m.ConversationID = "next", conv
		if !errors.Is(b.Deliver(ctx, m), freehand.ErrUnknown) {
			t.Fatal("lost conversation fence")
		}
	}
}
