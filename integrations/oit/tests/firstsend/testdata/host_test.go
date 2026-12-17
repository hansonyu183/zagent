package httpapi_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hansonyu183/oit-go/cmd/oit/httpapi"
	"github.com/hansonyu183/oit-go/internal/configuration"
	"github.com/hansonyu183/oit-go/internal/identity"
	"github.com/hansonyu183/oit-go/internal/infra/postgres"
	"github.com/hansonyu183/oit-go/internal/store"
	"github.com/hansonyu183/oit-go/internal/usecase"
	"github.com/hansonyu183/zagent/adapters/channel"
	"github.com/hansonyu183/zagent/integrations/oit"
	"github.com/hansonyu183/zagent/integrations/oit/employeehost"
	"github.com/hansonyu183/zagent/integrations/oit/firstsend"
	"github.com/hansonyu183/zagent/integrations/oit/presence"
)

type receiver struct {
	key   ed25519.PublicKey
	calls []string
}

func (e *receiver) Deliver(_ context.Context, m firstsend.Message, proof string) (employee.ChannelReceipt, error) {
	return e.receipt(firstsend.Deliver, m, proof)
}
func (e *receiver) Read(_ context.Context, id, conversation, proof string) (employee.ChannelReceipt, error) {
	return e.receipt(firstsend.Read, firstsend.Message{MessageID: id, ConversationID: conversation}, proof)
}
func (e *receiver) receipt(action string, m firstsend.Message, proof string) (employee.ChannelReceipt, error) {
	e.calls = append(e.calls, action)
	c, err := firstsend.Verify(e.key, proof, action, m, time.Now())
	if err != nil || c.Ledger != "east" || c.Operator != "worker" {
		return employee.ChannelReceipt{}, identity.ErrUnauthenticated
	}
	return employee.ChannelReceipt{MessageID: m.MessageID, ConversationID: m.ConversationID, State: "completed", Reply: "ok"}, nil
}

func TestEmployeeHost(t *testing.T) {
	root := os.Getenv("OIT_TEST_FIRSTSEND_SOCKET")
	if root == "" {
		t.Skip("run tests/firstsend/run.sh --host")
	}
	db, err := postgres.Open("oit_channel", "dbname=postgres host="+root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	business, err := postgres.Open("isolated", "dbname=east host="+root)
	if err != nil {
		t.Fatal(err)
	}
	defer business.Close()
	ledger := store.New(business, "east", postgres.DollarParameters, "")
	settings, err := configuration.New(t.Context(), "east", ledger)
	if err != nil {
		t.Fatal(err)
	}
	ledger.UseConfiguration(settings)
	deps := httpapi.Dependencies{SessionKey: bytes.Repeat([]byte{1}, 32),
		Authenticator: identity.NewAuthenticator(ledger),
		Purchases:     map[identity.LedgerID]*usecase.Service{"east": usecase.New("east", ledger)}}
	r := httptest.NewRequest("POST", "/api/v1/_session/signin", strings.NewReader(`{"operator":"worker","password":"abc123"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-OIT-Client", "service")
	r.Header.Set("X-OIT-Ledger", "east")
	w := httptest.NewRecorder()
	httpapi.New(deps).ServeHTTP(w, r)
	var session struct{ Token, CSRFToken string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &session) != nil {
		t.Fatal("login", w.Code)
	}
	r = httptest.NewRequest("POST", "/", nil)
	r.Header.Set("X-OIT-Ledger", "east")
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
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	entry := &receiver{key: pub}
	probes, readyAt := 0, 0
	probe := func(_ context.Context, a identity.Actor) (employee.AgentEntry, error) {
		if a.Ledger != "east" || a.Operator != "worker" {
			t.Fatal("wrong employee")
		}
		probes++
		if probes == readyAt {
			return entry, nil
		}
		return nil, nil
	}
	dispatch, err := employeehost.Bind(deps, employee.Channel{DB: db, MessageKey: key, PresenceKey: sign, Probe: probe}, root+"/zagent-presence", socket)
	if err != nil {
		t.Fatal(err)
	}

	// The real command connects to a test peer. Check every byte of each signed frame.
	input := firstsend.Request{ClientRequestID: "cold", Entry: "business", Text: "private"}
	run := func(want error, steps ...string) employee.ChannelReceipt {
		t.Helper()
		done := make(chan error, 1)
		go func() {
			for _, step := range steps {
				listener.SetDeadline(time.Now().Add(5 * time.Second))
				conn, e := listener.Accept()
				if e != nil {
					done <- e
					return
				}
				raw, e := io.ReadAll(conn)
				action, proof, _ := strings.Cut(string(raw), " ")
				expected, result, _ := strings.Cut(step, " ")
				c, v := presence.Verify(pk, proof, expected, time.Now())
				if e != nil || v != nil || action != expected || c.Ledger != "east" || c.Operator != "worker" {
					conn.Close()
					done <- errors.New("invalid presence frame")
					return
				}
				if input.ClientRequestID == "stop" {
					_, e = business.Exec("UPDATE mup_user SET state='B' WHERE user_id='worker'")
				}
				if e == nil {
					_, e = io.WriteString(conn, result)
				}
				conn.Close()
				if e != nil {
					done <- e
					return
				}
			}
			done <- nil
		}()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		got, e := dispatch(r.WithContext(ctx), input)
		if peer := <-done; peer != nil || !errors.Is(e, want) {
			t.Fatal(peer, e, want)
		}
		return got
	}
	pending := run(employee.ErrEntryPending, "status sleeping", "wake probe")
	if probes != 2 || pending.MessageID == "" || len(entry.calls) != 0 {
		t.Fatal("probe is not delivery")
	}
	run(channel.ErrDenied, "status denied")
	run(employee.ErrEntryPending, "status pending")
	readyAt = probes + 2
	got := run(nil, "status probe")
	if got.Reply != "ok" || got.MessageID != pending.MessageID || got.ConversationID != pending.ConversationID {
		t.Fatal("wrong receipt")
	}
	input.ClientRequestID = "stop"
	before := probes
	run(identity.ErrUnauthenticated, "status probe")
	if probes != before+1 {
		t.Fatal("disabled operator probed again")
	}
	if _, err = business.Exec("UPDATE mup_user SET state='A' WHERE user_id='worker'"); err != nil {
		t.Fatal(err)
	}
	listener.Close()
	run(channel.ErrUnconfirmed)
	input.ClientRequestID = "cold"
	input.Entry = "chat"
	readyAt = probes + 1
	if run(nil) != got {
		t.Fatal("retry")
	}
	input.ClientRequestID = "hot"
	readyAt = probes + 1
	run(nil)
	if strings.Join(entry.calls, ",") != "deliver,read,deliver" {
		t.Fatal(entry.calls)
	}
}
