// Compiled in an isolated archive of oit-go, alongside its real Dispatch.
package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"testing"

	"github.com/hansonyu183/oit-go/internal/firstsend"
	"github.com/hansonyu183/oit-go/internal/identity"
	"github.com/hansonyu183/oit-go/internal/infra/postgres"
	"github.com/hansonyu183/zagent/adapters/channel"
	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestEmployeeMemory(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	platform, err := pgxpool.New(ctx, "")
	check(err)
	defer platform.Close()
	private, err := pgxpool.New(ctx, "dbname=inbox")
	check(err)
	defer private.Close()
	_, err = private.Exec(ctx, freehand.Schema)
	check(err)
	db, err := postgres.Open("oit_channel", "dbname=channel")
	check(err)
	defer db.Close()
	actor := identity.Actor{Ledger: "trial", Operator: "worker"}
	dir := &sourceOperatorDirectory{operator: identity.Operator{ID: actor.Operator, State: "A"}}
	deps := Dependencies{Authenticator: identity.NewAuthenticator(dir), SessionKey: bytes.Repeat([]byte{1}, 32)}
	session, err := (sessions{key: deps.SessionKey}).issue(actor)
	check(err)
	r := ServiceRequest(http.MethodPost, string(actor.Ledger), "/", nil)
	r.Header.Set("Authorization", "Bearer "+session.Token)
	r.Header.Set("X-CSRF-Token", session.CSRFToken)
	pub, key, err := ed25519.GenerateKey(nil)
	check(err)
	blocked := errors.New("source revoked")
	revoked := false
	host := channel.Freehand[firstsend.Message, ChannelReceipt]{
		Platform: platform, Inbox: private, MessageKey: pub, PersonalMemory: true,
		CheckEntry: func(ctx context.Context, s freehand.Scope) error {
			if s != (freehand.Scope{Ledger: "trial", Operator: "worker", Agent: "alice"}) {
				t.Fatal("unexpected scope")
			}
			return deps.Authenticator.RequireActive(ctx, actor)
		},
		CheckSource: func(_ context.Context, _ freehand.Scope, purpose, id, conversation string) error {
			if revoked && purpose == "read" {
				return blocked
			}
			return nil
		},
	}
	c := Channel{DB: db, MessageKey: key, Probe: func(ctx context.Context, a identity.Actor) (AgentEntry, error) {
		return host.Probe(ctx, string(a.Ledger), string(a.Operator))
	}}
	send := func(id, text, reply string) ChannelReceipt {
		t.Helper()
		got, err := c.Dispatch(r, deps, firstsend.Request{ClientRequestID: id, Entry: "chat", Text: text})
		check(err)
		if got.State != "completed" || got.Reply != reply {
			t.Fatal("wrong employee reply", id)
		}
		return got
	}
	first := send("set", "/记忆 记住 格式 表格", "已记住格式=表格")
	before := send("before", "cold-marker before", "recorded")
	send("forget", "/记忆 忘记 格式", "已忘记格式")
	if send("set", "/记忆 记住 格式 表格", "已记住格式=表格") != first {
		t.Fatal("retry changed receipt")
	}
	_, err = c.Dispatch(r, deps, firstsend.Request{ClientRequestID: "stale", ConversationID: before.ConversationID, Entry: "chat", Text: "cold-marker stale"})
	if !errors.Is(err, freehand.ErrMemoryChanged) {
		t.Fatal("stale resume", err)
	}
	send("after", "cold-marker after", "recorded")
	revoked = true
	reply, err := c.Dispatch(r, deps, firstsend.Request{ClientRequestID: "set", Entry: "chat", Text: "/记忆 记住 格式 表格"})
	if err == nil || reply.Reply != "" {
		t.Fatal("revoked replay")
	}
}
