package local_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/freehandhost/local"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/principal"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestProbe(t *testing.T) {
	phase := os.Getenv("ZA40_PROBE")
	if phase == "" {
		t.Skip("requires tests.runtime.probe")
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
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := principal.Identity{Channel: "trial", Subject: "worker"}
	allowed := true
	reads := 0
	host := local.Host{
		CheckEntry: func(_ context.Context, s freehand.Scope) error {
			if !allowed || s != (freehand.Scope{Channel: "trial", Subject: "worker", Agent: "alice"}) {
				return governance.Forbidden
			}
			return nil
		},
		Receiver: firstsend.Receiver{
			Platform: platform, MessageKey: pub,
			Inbox: freehand.Inbox{DB: private, Command: freehandhost.Command(platform)},
			CheckSource: func(_ context.Context, _ freehand.Scope, purpose, mid, cid string) error {
				if purpose != "read" || mid != "absent" || cid != "test" {
					t.Fatal("unexpected source check")
				}
				reads++
				return nil
			},
		},
	}
	if phase == "boot" {
		checkDeliveryBoot(t, ctx, host, id, key)
		return
	}
	if phase == "cold" {
		if _, err = private.Exec(ctx, freehand.Schema); err != nil {
			t.Fatal(err)
		}
	}
	entry, err := host.Probe(ctx, id)
	switch phase {
	case "cold":
		if entry != nil || err != nil {
			t.Fatal("expected sleeping", err)
		}
		if _, err = host.Probe(ctx, principal.Identity{Channel: "trial", Subject: "manager"}); !errors.Is(err, governance.Forbidden) {
			t.Fatal("dedicated identity accepted", err)
		}
		allowed = false
		if _, err = host.Probe(ctx, id); !errors.Is(err, governance.Forbidden) {
			t.Fatal("denial treated as cold", err)
		}
	case "hot":
		if err != nil || entry == nil || reads != 0 {
			t.Fatal("local receiver unavailable", err)
		}
		// Exercise the returned C receiver separately with a signed read of an
		// absent ID. No message is prepared or delivered.
		proof := sign(t, key, id, "read", "absent", "test", "")
		if _, err = entry.Read(ctx, "absent", "test", proof); !errors.Is(err, freehand.ErrUnknown) || reads != 1 {
			t.Fatal("private read not reached", err)
		}
		allowed = false
		if _, err = entry.Read(ctx, "absent", "test", proof); err == nil || reads != 1 {
			t.Fatal("stale admission")
		}
	case "paused", "missing":
		if entry != nil || err == nil {
			t.Fatal("unavailable treated as hot or sleeping")
		}
	default:
		t.Fatal(phase)
	}
}

func sign(t *testing.T, key ed25519.PrivateKey, id principal.Identity, purpose, mid, cid, digest string) string {
	t.Helper()
	now := time.Now().Unix()
	fields := map[string]any{"aud": "zagent.freehand", "purpose": purpose, "channel": id.Channel, "subject": id.Subject, "messageId": mid, "conversationId": cid, "iat": now, "exp": now + 30}
	if digest != "" {
		fields["fingerprint"] = digest
	}
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	payload := encode(data)
	return payload + "." + encode(ed25519.Sign(key, []byte(payload)))
}

func checkDeliveryBoot(t *testing.T, ctx context.Context, host local.Host, id principal.Identity, key ed25519.PrivateKey) {
	if _, err := host.Receiver.Inbox.DB.Exec(ctx, freehand.Schema); err != nil {
		t.Fatal(err)
	}
	host.Receiver.CheckSource = func(context.Context, freehand.Scope, string, string, string) error { return nil }
	barrier := func(phase string) {
		fmt.Println(phase)
		var ack string
		if _, err := fmt.Scanln(&ack); err != nil || ack != "ok" {
			t.Fatal("barrier", phase, err)
		}
	}
	command := host.Receiver.Inbox.Command
	pause := false
	host.Receiver.Inbox.Command = func(ctx context.Context, agent string) *exec.Cmd {
		if pause {
			barrier("claimed")
		}
		return command(ctx, agent)
	}
	probe := func() *firstsend.Receiver {
		r, err := host.Probe(ctx, id)
		if err != nil || r == nil {
			t.Fatal("probe", err)
		}
		return r
	}
	deliver := func(r *firstsend.Receiver, mid string) error {
		m := freehand.Message{MessageID: mid, ConversationID: mid, Entry: "chat", Text: "cold-marker"}
		raw, err := json.Marshal(map[string]any{"messageId": mid, "conversationId": mid, "entry": m.Entry, "text": m.Text})
		if err != nil {
			t.Fatal(err)
		}
		return r.DeliverPrepared(ctx, raw, sign(t, key, id, "deliver", mid, mid, fmt.Sprintf("%x", m.Fingerprint())))
	}
	if err := deliver(probe(), "done"); err != nil {
		t.Fatal(err)
	}
	entry := probe()
	pause = true
	if err := deliver(entry, "pending"); !errors.Is(err, freehand.ErrUnknown) {
		t.Fatal("expected unresolved claim", err)
	}
	pause = false
	for _, mid := range []string{"done", "pending"} {
		text, err := entry.Read(ctx, mid, mid, sign(t, key, id, "read", mid, mid, ""))
		if mid == "done" && (err != nil || text != "recorded") || mid == "pending" && !errors.Is(err, freehand.ErrUnknown) {
			t.Fatal("unexpected signed receipt", mid, err)
		}
	}
	barrier("read")
	if err := deliver(entry, "stale"); err == nil {
		t.Fatal("stale entry admitted")
	}
	if err := deliver(probe(), "fresh"); err != nil {
		t.Fatal("fresh delivery", err)
	}
}
