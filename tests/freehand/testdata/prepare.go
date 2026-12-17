// Compiled only through a read-only test overlay in the pinned oit-go module.
package httpapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/hansonyu183/oit-go/internal/configuration"
	"github.com/hansonyu183/oit-go/internal/firstsend"
	"github.com/hansonyu183/oit-go/internal/identity"
	"github.com/hansonyu183/oit-go/internal/infra/postgres"
	"github.com/hansonyu183/oit-go/internal/script/ds"
	"github.com/hansonyu183/oit-go/internal/store"
	"github.com/hansonyu183/oit-go/internal/usecase"
)

func TestPrepareSigned(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := postgres.Open("oit_channel", "")
	check(err)
	defer db.Close()
	dir := &sourceOperatorDirectory{operator: identity.Operator{ID: "worker", State: "A"}}
	h := api{authenticator: identity.NewAuthenticator(dir), sessions: sessions{key: make([]byte, 32)}}
	_, err = rand.Read(h.sessions.key)
	check(err)
	ledger := "trial"
	history := os.Getenv("ZA44_HISTORY") == "1"
	var ref firstsend.Context
	if name := os.Getenv("ZA40_WEST"); name != "" {
		ledger = "west"
		l := testStore(t, name, "west")
		h.purchases = map[identity.LedgerID]*usecase.Service{"west": usecase.New("west", l)}
		ref.Selection = &firstsend.Selection{
			{Document: firstsend.Document{Ledger: ledger, Type: "AB", Number: "AB-2"}, ID: "4"},
			{Document: firstsend.Document{Ledger: ledger, Type: "AB", Number: "AB-1"}, ID: "1"},
		}
	} else if os.Getenv("ZA40_PAYABLE") == "1" {
		payableAPI(t, &h)
		ref.Filters = &firstsend.PayableFilters{Ledger: ledger, Report: ds.PayableID, Supplier: "S1", DueThrough: "2026-01-31"}
	}
	session, err := h.sessions.issue(identity.Actor{Ledger: identity.LedgerID(ledger), Operator: "worker"})
	check(err)
	r := ServiceRequest(http.MethodPost, ledger, "/", nil)
	r.Header.Set("Authorization", "Bearer "+session.Token)
	r.Header.Set("X-CSRF-Token", session.CSRFToken)
	pub, key, err := ed25519.GenerateKey(nil)
	check(err)
	check(os.WriteFile(os.Getenv("ZA40_KEY"), pub, 0600))
	type signed struct {
		Message       firstsend.Message
		Deliver, Read string
	}
	prepare := func(id, entry, text, conversation string) signed {
		prepared, err := h.prepareText(r, db, firstsend.Request{ClientRequestID: id, Entry: entry, Text: text, ConversationID: conversation, Context: ref})
		check(err)
		m := prepared.Message
		deliver, err := h.signMessage(r, db, key, firstsend.Deliver, m)
		check(err)
		if history {
			return signed{Message: m, Deliver: deliver}
		}
		read, err := h.signMessage(r, db, key, firstsend.Read, firstsend.Message{MessageID: m.MessageID, ConversationID: m.ConversationID})
		check(err)
		return signed{m, deliver, read}
	}
	var messages []signed
	if history {
		rows := *ref.Selection
		for i, id := range []string{"one", "two"} {
			ref = firstsend.Context{Document: &rows[i].Document}
			messages = append(messages, prepare(id, "business", "请归纳此单", ""))
		}
		ref = firstsend.Context{}
		messages = append(messages, prepare("three", "chat", "history-next", messages[1].Message.ConversationID))
	} else {
		const first = "首轮 cold-marker"
		const next = "续聊 hot-marker"
		m := prepare("one", "chat", first, "")
		retry := prepare("one", "business", first, "")
		ref = firstsend.Context{}
		messages = []signed{m, retry, prepare("two", "business", next, m.Message.ConversationID)}
		if os.Getenv("ZA40_UPDATE") == "1" {
			messages = append(messages, prepare("three", "chat", "fresh-marker", ""))
		} else {
			messages = append(messages, prepare("two", "chat", next, ""))
		}
		if os.Getenv("ZA49_HOLD") == "1" {
			ref.Selection = m.Message.Context.Selection
			messages = append(messages, prepare("held", "business", "held-marker", ""))
		}
	}
	data, err := json.Marshal(messages)
	check(err)
	check(os.WriteFile(os.Getenv("ZA40_PREPARED"), data, 0600))
}

func testStore(t *testing.T, name string, ledger identity.LedgerID) *store.Store {
	t.Helper()
	src, err := postgres.Open("isolated", "dbname="+name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.Close() })
	l := store.New(src, ledger, postgres.DollarParameters, "")
	cfg, err := configuration.New(t.Context(), ledger, l)
	if err != nil {
		t.Fatal(err)
	}
	l.UseConfiguration(cfg)
	return l
}

func payableAPI(t *testing.T, h *api) {
	l := testStore(t, "ledger", "trial")
	catalog, err := l.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.routing = map[identity.LedgerID]Routing{"trial": {Catalog: catalog}}
	h.browserDirectories = map[identity.LedgerID]BrowserDirectoryStore{"trial": l}
	h.reports = map[identity.LedgerID]*usecase.DSService{"trial": usecase.NewDS("trial", l, true)}
	h.partyLedgers = map[identity.LedgerID]*usecase.PartyService{"trial": usecase.NewParty("trial", l, nil, nil)}
}

// Test-only process boundary. The real fixed-report guard runs without a row reader.
func TestPayableAccess(t *testing.T) {
	var h api
	payableAPI(t, &h)
	actor := identity.Actor{Ledger: identity.LedgerID(os.Getenv("ZA40_LEDGER")), Operator: identity.OperatorID(os.Getenv("ZA40_OPERATOR"))}
	source := h.payableStore(actor.Ledger)
	if source == nil {
		t.Fatal("report unavailable")
	}
	err := source.ViewFixedReport(t.Context(), actor, ds.PayableID, false, nil)
	switch {
	case err == nil:
		fmt.Println("allowed")
	case errors.Is(err, usecase.ErrForbidden):
		fmt.Println("forbidden")
	default:
		t.Fatal(err)
	}
}
