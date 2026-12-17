package local_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/freehandhost/local"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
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
	id := oit.Identity{Ledger: "trial", Operator: "worker"}
	allowed := true
	reads := 0
	host := local.Host{
		CheckEntry: func(_ context.Context, s freehand.Scope) error {
			if !allowed || s != (freehand.Scope{Ledger: "trial", Operator: "worker", Agent: "alice"}) {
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
		if _, err = host.Probe(ctx, oit.Identity{Ledger: "trial", Operator: "manager"}); !errors.Is(err, governance.Forbidden) {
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
		now := time.Now().Unix()
		data, err := json.Marshal(map[string]any{"aud": "zagent.freehand", "purpose": "read", "ledger": id.Ledger, "operator": id.Operator, "messageId": "absent", "conversationId": "test", "iat": now, "exp": now + 30})
		if err != nil {
			t.Fatal(err)
		}
		encode := base64.RawURLEncoding.EncodeToString
		payload := encode(data)
		proof := payload + "." + encode(ed25519.Sign(key, []byte(payload)))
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
