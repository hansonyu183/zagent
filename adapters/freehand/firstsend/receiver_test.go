package firstsend

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/oit"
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
	var messages []struct {
		Message       json.RawMessage
		Deliver, Read string
	}
	if json.Unmarshal(raw, &messages) != nil || len(messages) != 4 {
		t.Fatal("missing Prepare output")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, "dbname=inbox")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	platform, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer platform.Close()
	pub, err := os.ReadFile(os.Getenv("ZA40_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	allowed := true
	b := Receiver{Platform: platform, MessageKey: pub}
	b.CheckSource = func(_ context.Context, s freehand.Scope, op, id, cid string) error {
		if s != (freehand.Scope{Ledger: "trial", Operator: "worker", Agent: "alice"}) || !allowed {
			return errors.New("source denied")
		}
		return nil
	}
	b.Inbox = freehand.Inbox{
		DB: db, Command: freehandhost.Command(platform),
		Observe: func(_ freehand.Scope, _, _ string, p freehand.Progress) {
			if p.Type == "model_call" {
				calls++
			}
		},
	}
	pair, entry, want := messages[:2], "chat", "recorded"
	switch os.Getenv("ZA40_PHASE") {
	case "cold":
		if _, err = db.Exec(ctx, freehand.Schema); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{`"operator":"other"`, `"replyTo":"previous"`, `"text":"replacement"`, `"session":"override"`} {
			if b.DeliverPrepared(ctx, append([]byte("{"+field+","), messages[0].Message[1:]...), messages[0].Deliver) == nil {
				t.Fatal("unexpected field accepted")
			}
		}
		ref := bytes.Replace(messages[0].Message, []byte(`"context":{}`), []byte(`"context":{"document":{}}`), 1)
		if b.DeliverPrepared(ctx, ref, messages[0].Deliver) == nil {
			t.Fatal("business reference accepted")
		}
		first := messages[0]
		if b.DeliverPrepared(ctx, first.Message, first.Read) == nil || b.DeliverPrepared(ctx, messages[2].Message, first.Deliver) == nil ||
			b.DeliverPrepared(ctx, bytes.Replace(first.Message, []byte(`"chat"`), []byte(`"business"`), 1), first.Deliver) == nil ||
			b.DeliverPrepared(ctx, bytes.Replace(first.Message, []byte("cold-marker"), []byte("changed"), 1), first.Deliver) == nil {
			t.Fatal("accepted wrong purpose, IDs or text")
		}
	case "hot":
		pair, entry, want = messages[2:], "business", "continued"
	default:
		t.Fatal("missing delivery phase")
	}
	var original freehand.Message
	if json.Unmarshal(pair[0].Message, &original) != nil || original.Entry != entry || !bytes.Equal(pair[0].Message, pair[1].Message) {
		t.Fatal("cross-entry retry changed original delivery")
	}
	for _, data := range pair {
		if err := b.DeliverPrepared(ctx, data.Message, data.Deliver); err != nil {
			t.Fatal(err)
		}
		if calls != 1 {
			t.Fatal("unexpected native model call count", calls)
		}
	}
	reply, err := b.Read(ctx, original.MessageID, original.ConversationID, pair[1].Read)
	if err != nil || reply != want {
		t.Fatal("original ID read failed", err)
	}
	if got, err := b.Read(ctx, original.MessageID, original.ConversationID, pair[0].Deliver); err == nil || got != "" {
		t.Fatal("delivery proof read reply")
	}
	if entry == "chat" {
		return
	}
	var first freehand.Message
	if err := json.Unmarshal(messages[0].Message, &first); err != nil || first.ConversationID != original.ConversationID {
		t.Fatal("conversation changed")
	}
	if got, err := b.Read(ctx, first.MessageID, first.ConversationID, messages[0].Read); err != nil || got != "recorded" {
		t.Fatal("lost original reply", err)
	}
	allowed = false
	if got, err := b.Read(ctx, original.MessageID, original.ConversationID, pair[0].Read); err == nil || got != "" {
		t.Fatal("revoked source exposed reply")
	}
	if b.DeliverPrepared(ctx, pair[0].Message, pair[0].Deliver) == nil {
		t.Fatal("retry ignored source revocation")
	}
	allowed = true
	service, err := oit.New(ctx, platform, os.Getenv("OIT_URL"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	binding := oit.Binding{Agent: "alice", Identity: oit.Identity{Ledger: "trial", Operator: "worker"}}
	if err := service.Stop(ctx, binding, oit.Unbound); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Read(ctx, original.MessageID, original.ConversationID, messages[3].Read); err == nil || got != "" {
		t.Fatal("previously verified proof survived unbinding")
	}
}

func TestMessageVector(t *testing.T) {
	path := os.Getenv("ZA40_VECTOR")
	if path == "" {
		t.Skip("run tests.freehand.firstsend")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		PublicKey, Ledger, Operator, Deliver, Read, WrongAudience string
		Now                                                       int64
		Message                                                   freehand.Message
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	pub, err := base64.RawURLEncoding.DecodeString(v.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	m := v.Message
	sum := m.Fingerprint()
	digest := hex.EncodeToString(sum[:])
	for _, tc := range []struct {
		proof, op, id, cid, fp string
		now                    int64
		valid                  bool
	}{
		{v.Deliver, "deliver", m.MessageID, m.ConversationID, digest, v.Now, true},
		{v.Read, "read", m.MessageID, m.ConversationID, "", v.Now, true},
		{v.WrongAudience, "deliver", m.MessageID, m.ConversationID, digest, v.Now, false},
		{v.Read, "read", m.MessageID, m.ConversationID, "", v.Now + 60, false},
		{v.Read, "read", m.MessageID, m.MessageID, "", v.Now, false},
		{v.Read, "read", m.ConversationID, m.ConversationID, "", v.Now, false},
	} {
		who, err := verify(pub, tc.proof, tc.op, tc.id, tc.cid, tc.fp, tc.now)
		if (err == nil) != tc.valid || tc.valid && (who.Ledger != v.Ledger || who.Operator != v.Operator) {
			t.Fatal("vector mismatch", tc.op)
		}
	}
	for _, key := range [][]byte{nil, make([]byte, 32)} {
		if _, err := verify(key, v.Read, "read", m.MessageID, m.ConversationID, "", v.Now); err == nil {
			t.Fatal("untrusted key")
		}
	}
}

func TestABVector(t *testing.T) {
	path := os.Getenv("ZA40_AB_VECTORS")
	if path == "" {
		t.Skip("run tests.freehand.ab")
	}
	for _, name := range []string{"ab-document-v1", "ab-selection-v1"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(path + "/" + name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var v struct {
				PublicKey, Deliver, Fingerprint string
				Now                             int64
				Message                         json.RawMessage
			}
			if err = json.Unmarshal(raw, &v); err != nil {
				t.Fatal(err)
			}
			key, err := base64.RawURLEncoding.DecodeString(v.PublicKey)
			if err != nil {
				t.Fatal(err)
			}
			m, err := prepared(v.Message)
			if err != nil {
				t.Fatal(err)
			}
			digest := m.Fingerprint()
			if hex.EncodeToString(digest[:]) != v.Fingerprint {
				t.Fatal("wrong AB fingerprint")
			}
			if _, err = verify(key, v.Deliver, "deliver", m.MessageID, m.ConversationID, v.Fingerprint, v.Now); err != nil {
				t.Fatal(err)
			}
			for _, extra := range []string{`"number":"AB-2",`, `"Number":"AB-1",`, `"rows":[],`} {
				if _, err = prepared(bytes.Replace(v.Message, []byte(`"number"`), []byte(extra+`"number"`), 1)); err == nil {
					t.Fatal("accepted ambiguous document")
				}
			}
			if rows := m.Context.Selection; len(rows) == 2 {
				for _, changed := range [][]freehand.Selected{{rows[1], rows[0]}, {rows[0]}, {rows[0], rows[0]}} {
					m.Context.Selection = changed
					altered := m.Fingerprint()
					if _, err := verify(key, v.Deliver, "deliver", m.MessageID, m.ConversationID, hex.EncodeToString(altered[:]), v.Now); err == nil {
						t.Fatal("accepted altered selection")
					}
				}
			}
		})
	}
}
