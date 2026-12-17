// Test-only overlay for oit-go #251. Runs before any network listener.
package httpapi

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/hansonyu183/oit-go/internal/firstsend"
	"github.com/hansonyu183/oit-go/internal/identity"
	"github.com/hansonyu183/oit-go/internal/infra/postgres"
	receiver "github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/tests/management/testdata/dispatch"
	"github.com/jackc/pgx/v5/pgxpool"
)

type endpoint struct {
	target *receiver.Receiver
	steps  *[]string
}

func (e endpoint) Deliver(ctx context.Context, m firstsend.Message, proof string) (ChannelReceipt, error) {
	*e.steps = append(*e.steps, "deliver")
	raw, err := json.Marshal(m)
	if err != nil {
		return ChannelReceipt{}, err
	}
	if err = e.target.DeliverPrepared(ctx, raw, proof); err != nil {
		return ChannelReceipt{}, err
	}
	// Lose the first acknowledgment after the real receiver persisted its reply.
	if m.Entry == "chat" {
		return ChannelReceipt{}, ErrDeliveryUnknown
	}
	// DeliverPrepared has no return payload. Dispatch must issue a signed Read.
	return ChannelReceipt{}, nil
}
func (e endpoint) Read(ctx context.Context, id, conversation, proof string) (ChannelReceipt, error) {
	*e.steps = append(*e.steps, "read")
	reply, err := e.target.Read(ctx, id, conversation, proof)
	if err != nil {
		return ChannelReceipt{}, err
	}
	return ChannelReceipt{MessageID: id, ConversationID: conversation, State: "completed", Reply: reply}, nil
}

func exerciseChannel(deps Dependencies, router http.Handler) {
	check := func(err error) {
		if err != nil {
			log.Fatal(err)
		}
	}
	login := httptest.NewRequest("POST", apiRoot+"/_session/signin", strings.NewReader(`{"operator":"worker","password":"abc123"}`))
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set("X-OIT-Client", "service")
	login.Header.Set(browserLedgerHeader, "trial")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, login)
	var session sessionResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &session) != nil {
		log.Fatal("employee sign-in failed")
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set(browserLedgerHeader, "trial")
	r.Header.Set("Authorization", "Bearer "+session.Token)
	r.Header.Set("X-CSRF-Token", session.CSRFToken)
	ctx := r.Context()
	db, err := postgres.Open("oit_channel", "dbname=channel")
	check(err)
	platform, err := pgxpool.New(ctx, "dbname=postgres")
	check(err)
	inbox, err := pgxpool.New(ctx, "dbname=inbox")
	check(err)
	pub, key, err := ed25519.GenerateKey(nil)
	check(err)
	pk, presence, err := ed25519.GenerateKey(nil)
	check(err)
	check(os.Setenv("ZAGENT_PRESENCE_PUBLIC_KEY", base64.RawURLEncoding.EncodeToString(pk)))
	host, err := dispatch.Open(ctx, platform, inbox, pub, func(ctx context.Context, ledger, operator string) error {
		return deps.Authenticator.RequireActive(ctx, identity.Actor{Ledger: identity.LedgerID(ledger), Operator: identity.OperatorID(operator)})
	})
	check(err)
	var steps []string
	c := Channel{DB: db, MessageKey: key, PresenceKey: presence}
	c.Manage = func(ctx context.Context, action, proof string) (EntryState, error) {
		steps = append(steps, action)
		running, ready, err := dispatch.Manage(ctx, platform, action, proof)
		switch {
		case err != nil:
			return EntryPending, err
		case !running:
			return EntrySleeping, nil
		case ready:
			return EntryReady, nil
		default:
			return EntryPending, nil
		}
	}
	c.Probe = func(ctx context.Context, a identity.Actor) (AgentEntry, error) {
		steps = append(steps, "probe")
		target, err := host.Probe(ctx, string(a.Ledger), string(a.Operator))
		if err != nil || target == nil {
			return nil, err
		}
		return endpoint{target, &steps}, nil
	}
	send := func(input firstsend.Request, path string) ChannelReceipt {
		steps = nil
		got, err := c.Dispatch(r, deps, input)
		check(err)
		if strings.Join(steps, " ") != path {
			log.Fatal("unexpected dispatch result ", steps)
		}
		log.Print(path)
		return got
	}
	cold := firstsend.Request{ClientRequestID: "one", Entry: "chat", Text: "首轮 cold-marker"}
	first := send(cold, "probe status wake probe deliver read")
	hot := firstsend.Request{ClientRequestID: "two", Entry: "business", Text: "续聊 hot-marker", ConversationID: first.ConversationID}
	second := send(hot, "probe deliver read")
	if first.State != "completed" || first.Reply != "recorded" || second.State != "completed" || second.Reply != "continued" {
		log.Fatal("unexpected initial replies")
	}
	cold.Entry = "business"
	hot.Entry = "chat"
	if send(cold, "probe read") != first || send(hot, "probe read") != second || host.Calls != 2 {
		log.Fatal("retry changed receipt or executed again")
	}
	inbox.Close()
	platform.Close()
	check(db.Close())
	os.Exit(0)
}
