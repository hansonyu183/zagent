package firstsend

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/adapters/rpc"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPayableCheck(t *testing.T) {
	if PayableCheck(nil) != nil {
		t.Fatal("missing checker must stay unavailable")
	}
	blocked := errors.New("source unavailable")
	var got oit.Binding
	check := PayableCheck(func(_ context.Context, b oit.Binding) error {
		got = b
		return blocked
	})
	for _, scope := range []freehand.Scope{{Ledger: "trial", Operator: "worker", Agent: "alice"}, {Ledger: "other", Operator: "buyer", Agent: "bob"}} {
		if check(context.Background(), scope) != blocked || got.Agent != scope.Agent || got.Ledger != scope.Ledger || got.Operator != scope.Operator {
			t.Fatal("current binding or denial lost")
		}
	}
}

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
	target := os.Getenv("ZA49_TARGET")
	if target != "" {
		b.Inbox.Command = rpc.Command(os.Getenv("ZAGENT_SOCKET"), target)
	}
	payable := os.Getenv("ZA40_PAYABLE") == "1"
	checks := 0
	if payable {
		b.Inbox.CheckPayables = PayableCheck(func(ctx context.Context, s oit.Binding) error {
			checks++
			cmd := exec.CommandContext(ctx, os.Getenv("PGHOST")+"/sign", "-test.run=^TestPayableAccess$")
			cmd.Env = []string{"PGHOST=" + os.Getenv("PGHOST"), "PGUSER=postgres", "ZA40_LEDGER=" + s.Ledger, "ZA40_OPERATOR=" + s.Operator}
			out, err := cmd.Output()
			if err != nil {
				t.Fatal("permission probe failed", err)
			}
			switch string(out) {
			case "allowed\nPASS\n":
				return nil
			case "forbidden\nPASS\n":
				return errors.New("forbidden")
			default:
				t.Fatal("missing upstream decision")
				return denied
			}
		})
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
		first := messages[0]
		var ref []byte
		if payable {
			ref = bytes.Replace(first.Message, []byte(`"filters":`), []byte(`"selection":[],"filters":`), 1)
		} else {
			ref = bytes.Replace(first.Message, []byte(`"context":{}`), []byte(`"context":{"document":{}}`), 1)
		}
		if b.DeliverPrepared(ctx, ref, first.Deliver) == nil {
			t.Fatal("ambiguous or incomplete context accepted")
		}
		if payable {
			missing := b
			missing.Inbox.CheckPayables = nil
			if missing.DeliverPrepared(ctx, first.Message, first.Deliver) == nil || calls != 0 {
				t.Fatal("missing payable checker accepted")
			}
		}
		if b.DeliverPrepared(ctx, first.Message, first.Read) == nil || b.DeliverPrepared(ctx, messages[2].Message, first.Deliver) == nil ||
			b.DeliverPrepared(ctx, bytes.Replace(first.Message, []byte(`"chat"`), []byte(`"business"`), 1), first.Deliver) == nil ||
			b.DeliverPrepared(ctx, bytes.Replace(first.Message, []byte("cold-marker"), []byte("changed"), 1), first.Deliver) == nil {
			t.Fatal("accepted wrong purpose, IDs or text")
		}
	case "updated":
		var first, next freehand.Message
		if json.Unmarshal(messages[0].Message, &first) != nil || json.Unmarshal(messages[2].Message, &next) != nil || first.ConversationID != next.ConversationID {
			t.Fatal("wrong conversation")
		}
		read := func() (string, error) { return b.Read(ctx, first.MessageID, first.ConversationID, messages[0].Read) }
		allowed = false
		if reply, err := read(); err == nil || reply != "" {
			t.Fatal("read bypassed current authorization")
		}
		allowed = true
		if reply, err := read(); err != nil || reply != "recorded" || calls != 0 {
			t.Fatal("completed read invoked model or lost reply", err)
		}
		if err := b.DeliverPrepared(ctx, messages[2].Message, messages[2].Deliver); !errors.Is(err, freehand.ErrUnknown) || calls != 0 {
			t.Fatal("old session continued", err)
		}
		pair, want = messages[3:], "fresh-v2"
		allowed = false
		if b.DeliverPrepared(ctx, pair[0].Message, pair[0].Deliver) == nil {
			t.Fatal("delivery bypassed current authorization")
		}
		allowed = true
	case "hot":
		if target != "" {
			first := messages[0]
			if err := b.DeliverPrepared(ctx, first.Message, first.Deliver); err != nil || calls != 0 {
				t.Fatal("restart replay", err)
			}
		}
		pair, entry, want = messages[2:], "business", "continued"
	default:
		t.Fatal("missing delivery phase")
	}
	var original freehand.Message
	if json.Unmarshal(pair[0].Message, &original) != nil || original.Entry != entry || (len(pair) == 2 && !bytes.Equal(pair[0].Message, pair[1].Message)) {
		t.Fatal("cross-entry retry changed original delivery")
	}
	if target != "" {
		command := b.Inbox.Command
		if command(ctx, "bot") != nil {
			t.Fatal("wrong agent reached pinned sandbox")
		}
		started := false
		b.Inbox.Command = func(ctx context.Context, agent string) *exec.Cmd {
			if started {
				t.Fatal("duplicate RPC execution")
			}
			started = true
			var pending bool
			if err := db.QueryRow(ctx, `SELECT native_session IS NULL AND reply IS NULL FROM freehand_messages
 WHERE agent=$1 AND message_id=$2 AND conversation=$3`, agent, original.MessageID, original.ConversationID).Scan(&pending); err != nil || !pending {
				t.Fatal("claim missing before RPC execution", err)
			}
			if err := b.DeliverPrepared(ctx, pair[len(pair)-1].Message, pair[len(pair)-1].Deliver); !errors.Is(err, freehand.ErrUnknown) {
				t.Fatal("in-flight retry", err)
			}
			return command(ctx, agent)
		}
	}
	for _, data := range pair {
		if err := b.DeliverPrepared(ctx, data.Message, data.Deliver); err != nil {
			t.Fatal(err)
		}
		if calls != 1 {
			t.Fatal("unexpected native model call count", calls)
		}
	}
	reply, err := b.Read(ctx, original.MessageID, original.ConversationID, pair[len(pair)-1].Read)
	if err != nil || reply != want {
		t.Fatal("original ID read failed", err)
	}
	if got, err := b.Read(ctx, original.MessageID, original.ConversationID, pair[0].Deliver); err == nil || got != "" {
		t.Fatal("delivery proof read reply")
	}
	if payable && checks != 3 {
		t.Fatal("expected recheck on delivery, retry and read", checks)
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
	if payable {
		ledger, err := pgxpool.New(ctx, "dbname=ledger")
		if err != nil {
			t.Fatal(err)
		}
		defer ledger.Close()
		tag, err := ledger.Exec(ctx, `DELETE FROM isolated.mup_role_priv WHERE role_id='buyer' AND priv_obj_id='ebm_rep.pay'`)
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatal("revoke failed", err)
		}
		for _, data := range messages {
			var m freehand.Message
			if err = json.Unmarshal(data.Message, &m); err != nil {
				t.Fatal(err)
			}
			if b.DeliverPrepared(ctx, data.Message, data.Deliver) == nil {
				t.Fatal("revoked retry accepted")
			}
			if got, err := b.Read(ctx, m.MessageID, m.ConversationID, data.Read); err == nil || got != "" {
				t.Fatal("revoked history disclosed")
			}
		}
		if calls != 1 || checks != 12 {
			t.Fatal("unexpected executions or checks", calls, checks)
		}
		t.Log("payable scope revoked: both original and derived replies withheld")
		return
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
	path := os.Getenv("ZA40_VECTORS")
	if path == "" {
		t.Skip("run tests.freehand.firstsend")
	}
	raw, err := os.ReadFile(path + "/message-v1.json")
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

func TestReferenceVectors(t *testing.T) {
	path := os.Getenv("ZA40_VECTORS")
	if path == "" {
		t.Skip("run tests.freehand.ab")
	}
	for _, name := range []string{"ab-document-v1", "ab-selection-v1", "payable-filters-v1"} {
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
				t.Fatal("wrong reference fingerprint")
			}
			if _, err = verify(key, v.Deliver, "deliver", m.MessageID, m.ConversationID, v.Fingerprint, v.Now); err != nil {
				t.Fatal(err)
			}
			rejectChange := func() {
				t.Helper()
				altered := m.Fingerprint()
				if _, err := verify(key, v.Deliver, "deliver", m.MessageID, m.ConversationID, hex.EncodeToString(altered[:]), v.Now); err == nil {
					t.Fatal("accepted altered reference")
				}
			}
			if f := m.Context.Filters; f != nil {
				supplier, date := *f, *f
				supplier.Supplier = "S2"
				date.DueThrough = "2026-02-01"
				for _, changed := range []*freehand.PayableFilters{&supplier, &date, nil} {
					m.Context.Filters = changed
					rejectChange()
				}
				for _, extra := range []string{`"supplier":"S2",`, `"Supplier":"S1",`, `"sql":"ignored",`} {
					if _, err = prepared(bytes.Replace(v.Message, []byte(`"supplier"`), []byte(extra+`"supplier"`), 1)); err == nil {
						t.Fatal("accepted ambiguous filters")
					}
				}
				return
			}
			for _, extra := range []string{`"number":"AB-2",`, `"Number":"AB-1",`, `"rows":[],`} {
				if _, err = prepared(bytes.Replace(v.Message, []byte(`"number"`), []byte(extra+`"number"`), 1)); err == nil {
					t.Fatal("accepted ambiguous document")
				}
			}
			if rows := m.Context.Selection; len(rows) == 2 {
				for _, changed := range [][]freehand.Selected{{rows[1], rows[0]}, {rows[0]}, {rows[0], rows[0]}} {
					m.Context.Selection = changed
					rejectChange()
				}
			}
		})
	}
}
