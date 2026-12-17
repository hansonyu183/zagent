// Test-only overlay for oit-go. Runs before any network listener.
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

type channelRun struct {
	request  *http.Request
	deps     Dependencies
	channel  Channel
	host     *dispatch.Host
	steps    []string
	lastRead string
}

type endpoint struct {
	target *receiver.Receiver
	run    *channelRun
}

func (e endpoint) Deliver(ctx context.Context, m firstsend.Message, proof string) (ChannelReceipt, error) {
	e.run.steps = append(e.run.steps, "deliver")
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
	e.run.steps = append(e.run.steps, "read")
	reply, err := e.target.Read(ctx, id, conversation, proof)
	if err != nil {
		return ChannelReceipt{}, err
	}
	e.run.lastRead = proof
	return ChannelReceipt{MessageID: id, ConversationID: conversation, State: "completed", Reply: reply}, nil
}

func exerciseChannel(deps Dependencies, router http.Handler) {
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
	runChannel(deps, session.Token, session.CSRFToken)
	os.Exit(0)
}

func runChannel(deps Dependencies, token, csrf string) {
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set(browserLedgerHeader, "trial")
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-CSRF-Token", csrf)
	check := func(err error) {
		if err != nil {
			log.Fatal(err)
		}
	}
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
	run := &channelRun{request: r, deps: deps, host: host, channel: Channel{DB: db, MessageKey: key, PresenceKey: presence}}
	run.channel.Manage = func(ctx context.Context, action, proof string) (EntryState, error) {
		run.steps = append(run.steps, action)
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
	run.channel.Probe = func(ctx context.Context, a identity.Actor) (AgentEntry, error) {
		run.steps = append(run.steps, "probe")
		target, err := host.Probe(ctx, string(a.Ledger), string(a.Operator))
		if err != nil || target == nil {
			return nil, err
		}
		return endpoint{target, run}, nil
	}
	run.scenario()
	inbox.Close()
	platform.Close()
	check(db.Close())
}

func (run *channelRun) send(input firstsend.Request, path string) ChannelReceipt {
	run.steps = nil
	got, err := run.channel.Dispatch(run.request, run.deps, input)
	if err != nil || strings.Join(run.steps, " ") != path {
		log.Fatal("unexpected dispatch result ", run.steps, err)
	}
	log.Print(path)
	return got
}
