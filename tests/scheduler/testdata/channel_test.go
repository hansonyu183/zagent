// Compiled only in the private oit-go archive. Use its signed test receiver.
package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hansonyu183/oit-go/internal/identity"
	"github.com/hansonyu183/oit-go/internal/infra/postgres"
	"github.com/hansonyu183/zagent/adapters/channel"
	"github.com/hansonyu183/zagent/integrations/oit"
	"github.com/hansonyu183/zagent/integrations/oit/firstsend"
	"github.com/hansonyu183/zagent/integrations/oit/presence"
)

func TestEmployeeTiming(t *testing.T) {
	root := os.Getenv("PGHOST")
	db, err := postgres.Open("oit_channel", "dbname=postgres")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	dir := &sourceOperatorDirectory{operator: identity.Operator{ID: "worker", State: "A"}}
	deps := Dependencies{Authenticator: identity.NewAuthenticator(dir), SessionKey: bytes.Repeat([]byte{1}, 32)}
	session, err := (sessions{key: deps.SessionKey}).issue(identity.Actor{Ledger: "east", Operator: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	r := ServiceRequest(http.MethodPost, "east", "/", nil)
	r.Header.Set("Authorization", "Bearer "+session.Token)
	r.Header.Set("X-CSRF-Token", session.CSRFToken)
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pk, sign, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	socket := root + "/presence"
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	// The test management peer verifies both actual proofs
	// from Dispatch after crossing the CLI and the private socket.
	done := make(chan bool, 1)
	go func() {
		for _, step := range []struct{ action, result string }{{"status", "sleeping"}, {"wake", "probe"}} {
			conn, err := listener.Accept()
			if err != nil {
				done <- false
				return
			}
			raw, err := io.ReadAll(conn)
			action, proof, _ := strings.Cut(string(raw), " ")
			claims, e := presence.Verify(pk, proof, step.action, time.Now())
			ok := err == nil && e == nil && action == step.action && claims.Ledger == "east" && claims.Operator == "worker"
			if ok {
				_, err = io.WriteString(conn, step.result)
			}
			conn.Close()
			if !ok || err != nil {
				done <- false
				return
			}
		}
		done <- true
	}()
	entry := &localEntry{t: t, key: pub}
	probes := 0
	c := employee.Channel{DB: db, MessageKey: key, PresenceKey: sign,
		Manage: channel.Manage(root+"/zagent-presence", socket, employee.EntryPending, employee.EntrySleeping, employee.EntryReady),
		Probe: func(context.Context, identity.Actor) (employee.AgentEntry, error) {
			probes++
			if probes <= 2 {
				return nil, nil
			}
			return entry, nil
		}}
	input := firstsend.Request{ClientRequestID: "timed", Entry: "chat", Text: "hello"}
	clock := channel.Begin(input.ClientRequestID)
	sent := time.Now()
	pending, err := c.Dispatch(r, deps, input)
	if !errors.Is(err, employee.ErrEntryPending) || probes != 2 || !<-done || pending.MessageID == "" || pending.ConversationID == "" {
		t.Fatal("expected signed cold probe")
	}
	clock.Receive(input.ClientRequestID, pending.MessageID, pending.ConversationID, pending.State, false)
	if clock.Times() != (channel.Times{}) {
		t.Fatal("pending counted as feedback")
	}
	waited := time.Since(sent)
	for i := 0; i < 2; i++ {
		got, err := c.Dispatch(r, deps, input)
		if err != nil || got.Reply != "local answer" || clock.Receive(input.ClientRequestID, got.MessageID, got.ConversationID, got.State, true) != (i == 0) {
			t.Fatal("unexpected channel receipt")
		}
	}
	if strings.Join(entry.calls, ",") != "deliver,read" || clock.Times().Completed < waited {
		t.Fatal("lost original start or repeated delivery")
	}
	t.Log("test channel completion only", clock.Times().Completed)
}
