package httpapi

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/hansonyu183/oit-go/internal/configuration"
	"github.com/hansonyu183/oit-go/internal/identity"
	"github.com/hansonyu183/oit-go/internal/infra/postgres"
	"github.com/hansonyu183/oit-go/internal/store"
	"github.com/hansonyu183/oit-go/internal/usecase"
	"github.com/hansonyu183/zagent/integrations/oit"
	"github.com/hansonyu183/zagent/integrations/oit/firstsend"
)

func TestFirstSend(t *testing.T) {
	socket := os.Getenv("OIT_TEST_FIRSTSEND_SOCKET")
	if socket == "" {
		t.Skip("run tests/firstsend/run.sh")
	}
	db, err := postgres.Open("oit_channel", "dbname=postgres host="+socket)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	dir := &sourceOperatorDirectory{operator: identity.Operator{ID: "worker", State: "A"}}
	h := api{authenticator: identity.NewAuthenticator(dir), sessions: sessions{key: bytes.Repeat([]byte{1}, 32)}}
	online := func(ledger string) *http.Request {
		session, err := h.sessions.issue(identity.Actor{Ledger: identity.LedgerID(ledger), Operator: dir.operator.ID})
		if err != nil {
			t.Fatal(err)
		}
		r := ServiceRequest(http.MethodPost, ledger, "/", nil)
		r.Header.Set("Authorization", "Bearer "+session.Token)
		r.Header.Set("X-CSRF-Token", session.CSRFToken)
		return r
	}
	r := online("east")
	input := firstsend.Request{ClientRequestID: "one", Entry: "chat", Text: "核对收货"}
	var messages [2]firstsend.Prepared
	var won [2]bool
	var wg sync.WaitGroup
	for i, entry := range []string{"chat", "business"} {
		wg.Go(func() {
			req := input
			req.Entry = entry
			m, err := employee.Prepare(testAuthority(h), r, db, req)
			if err != nil {
				t.Error(err)
			}
			messages[i] = m
			if err == nil && !m.Attempted {
				won[i], err = m.BeginDelivery(t.Context(), db)
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	m := messages[0].Message
	if os.Getenv("OIT_FIRSTSEND_PASS") == "initial" && won[0] == won[1] {
		t.Fatal("expected exactly one delivery claim", won)
	}
	if m.MessageID == "" || m.ConversationID == "" || m != messages[1].Message || m.Text != input.Text {
		t.Fatal(messages)
	}
	other, err := employee.Prepare(testAuthority(h), online("west"), db, input)
	if err != nil || other.MessageID == m.MessageID || other.ConversationID == m.ConversationID {
		t.Fatal(other, err)
	}
	changed := input
	changed.Text += "!"
	if _, err := employee.Prepare(testAuthority(h), r, db, changed); !errors.Is(err, usecase.ErrConflict) {
		t.Fatal("changed text", err)
	}
	changed = input
	changed.ConversationID = other.ConversationID
	if _, err := employee.Prepare(testAuthority(h), r, db, changed); !errors.Is(err, usecase.ErrConflict) {
		t.Fatal("changed conversation", err)
	}
	next := firstsend.Request{ClientRequestID: "two", Entry: "business", ConversationID: m.ConversationID, Text: "继续"}
	follow, err := employee.Prepare(testAuthority(h), r, db, next)
	if err != nil || follow.MessageID == m.MessageID || follow.ConversationID != m.ConversationID {
		t.Fatal(follow, err)
	}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	read := firstsend.Message{MessageID: m.MessageID, ConversationID: m.ConversationID}
	for purpose, msg := range map[string]firstsend.Message{firstsend.Deliver: m, firstsend.Read: read} {
		proof, err := employee.Sign(testAuthority(h), r, db, key, purpose, msg)
		if err != nil {
			t.Fatal(err)
		}
		c, err := firstsend.Verify(pub, proof, purpose, msg, time.Now())
		if err != nil || c.Ledger != "east" || c.Operator != "worker" {
			t.Fatal(c, err)
		}
	}
	deny := func(t *testing.T, req *http.Request, purpose string, msg firstsend.Message) {
		t.Helper()
		if proof, err := employee.Sign(testAuthority(h), req, db, key, purpose, msg); err == nil || proof != "" {
			t.Fatal("unexpected message proof", purpose)
		}
	}
	altered := m
	altered.Text += "!"
	deny(t, r, firstsend.Deliver, altered)
	deny(t, online("west"), firstsend.Read, read)
	deny(t, r, firstsend.Read, firstsend.Message{MessageID: m.MessageID, ConversationID: other.ConversationID})
	t.Run("AB reference", func(t *testing.T) {
		// Same operator and session across isolated permission snapshots.
		source := func(name string) *usecase.Service {
			sourceDB, err := postgres.Open("isolated", "dbname="+name+" host="+socket)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sourceDB.Close() })
			ledger := store.New(sourceDB, "east", postgres.DollarParameters, "")
			settings, err := configuration.New(t.Context(), "east", ledger)
			if err != nil {
				t.Fatal(err)
			}
			ledger.UseConfiguration(settings)
			catalog, err := ledger.Catalog(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			h.routing = map[identity.LedgerID]Routing{"east": {Catalog: catalog, VoucherNumber: ledger.VoucherNumber}}
			t.Run("browser AB "+name, func(t *testing.T) {
				router := New(Dependencies{Routing: h.routing, SessionKey: h.sessions.key, Authenticator: identity.NewAuthenticator(ledger),
					BrowserReceipts: map[identity.LedgerID]*BrowserVoucherServices{"east": {Records: ledger, Catalog: ledger, Choices: ledger,
						Purchase: usecase.NewBrowserPurchaseDrafts(ledger, time.UTC), Sales: usecase.NewBrowserSalesDrafts(ledger, time.UTC),
						Customer: ledger, SupplierPayment: ledger, SupplierAdvance: ledger}}})
				testBrowserAB(t, router, r.Header.Get("Authorization"), name)
			})
			if name == "revoked" {
				return nil
			}
			h.browserDirectories = map[identity.LedgerID]BrowserDirectoryStore{"east": ledger}
			h.reports = map[identity.LedgerID]*usecase.DSService{"east": usecase.NewDS("east", ledger, true)}
			h.partyLedgers = map[identity.LedgerID]*usecase.PartyService{"east": usecase.NewParty("east", ledger, nil, nil)}
			return usecase.New("east", ledger)
		}
		h.purchases = map[identity.LedgerID]*usecase.Service{"east": source("east")}
		queryID := testPayableBrowser(t, h, r, "")
		t.Run("dispatch", func(t *testing.T) { testDispatch(t, db, h, r) })
		filtered := payableRequest()
		original, err := employee.Prepare(testAuthority(h), r, db, filtered)
		if err != nil {
			t.Fatal(err)
		}
		f := filtered.Context.Filters
		f.Supplier = "S2"
		if _, err = employee.Prepare(testAuthority(h), r, db, filtered); !errors.Is(err, usecase.ErrConflict) {
			t.Fatal("changed supplier", err)
		}
		f.Supplier = "S1"
		f.DueThrough = "2026-02-30"
		if _, err = employee.Prepare(testAuthority(h), r, db, filtered); !errors.Is(err, usecase.ErrInvalidInput) {
			t.Fatal("invalid due date", err)
		}
		f.DueThrough = "2026-01-31"
		f.Ledger = "west"
		if _, err = employee.Prepare(testAuthority(h), r, db, filtered); !errors.Is(err, usecase.ErrInvalidInput) {
			t.Fatal("cross-ledger filters", err)
		}

		doc := firstsend.Document{Ledger: "east", Type: "AB", Number: "AB-1"}
		req := firstsend.Request{ClientRequestID: "receipt", Entry: "business", Text: "核对收货", Context: firstsend.Context{Document: &doc}}
		dir.operator.ID = "sourceonly"
		if _, err := employee.Prepare(testAuthority(h), online("east"), db, req); !errors.Is(err, usecase.ErrForbidden) {
			t.Fatal("missing AB read permission", err)
		}
		dir.operator.ID = "worker"
		ab, err := employee.Prepare(testAuthority(h), r, db, req)
		if err != nil {
			t.Fatal(err)
		}
		req.Entry = "chat"
		retry, err := employee.Prepare(testAuthority(h), r, db, req)
		if err != nil || retry.MessageID != ab.MessageID || retry.Entry != "business" || *retry.Context.Document != doc {
			t.Fatal(retry, err)
		}
		ids := firstsend.Message{MessageID: ab.MessageID, ConversationID: ab.ConversationID}
		for purpose, msg := range map[string]firstsend.Message{firstsend.Deliver: ab.Message, firstsend.Read: ids} {
			proof, err := employee.Sign(testAuthority(h), r, db, key, purpose, msg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = firstsend.Verify(pub, proof, purpose, msg, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		doc.Number = "AB-2"
		if _, err = employee.Prepare(testAuthority(h), r, db, req); !errors.Is(err, usecase.ErrConflict) {
			t.Fatal("swapped AB", err)
		}
		swapped := ab.Message
		swapped.Context = req.Context
		deny(t, r, firstsend.Deliver, swapped)
		doc.Number = "AB-1"
		doc.Ledger = "west"
		if _, err = employee.Prepare(testAuthority(h), r, db, req); !errors.Is(err, usecase.ErrInvalidInput) {
			t.Fatal("ledger mismatch", err)
		}
		doc.Ledger = "east"
		selected := selectedReceipts()
		picked, err := employee.Prepare(testAuthority(h), r, db, selected)
		if err != nil {
			t.Fatal(err)
		}
		rows := *selected.Context.Selection
		rows[0], rows[1] = rows[1], rows[0]
		if _, err = employee.Prepare(testAuthority(h), r, db, selected); !errors.Is(err, usecase.ErrConflict) {
			t.Fatal("changed order", err)
		}
		rows[1].Ledger = "west"
		if _, err = employee.Prepare(testAuthority(h), r, db, selected); !errors.Is(err, usecase.ErrInvalidInput) {
			t.Fatal("mixed ledgers", err)
		}
		rows[1].Ledger = "east"
		rows[1].Number = "AB-1"
		if _, err = employee.Prepare(testAuthority(h), r, db, selected); !errors.Is(err, usecase.ErrNotFound) {
			t.Fatal("wrong number for ID", err)
		}

		h.purchases["east"] = source("limited")
		testPayableBrowser(t, h, r, queryID)
		if _, err = employee.Prepare(testAuthority(h), r, db, payableRequest()); !errors.Is(err, usecase.ErrForbidden) {
			t.Fatal("payable access restricted", err)
		}
		deny(t, r, firstsend.Deliver, original.Message)
		deny(t, r, firstsend.Read, firstsend.Message{MessageID: original.MessageID, ConversationID: original.ConversationID})
		if _, err = h.purchases["east"].FindPurchaseReceipt(t.Context(), picked.Actor, "AB-2"); err != nil {
			t.Fatal("first selected row still visible", err)
		}
		if _, err = employee.Prepare(testAuthority(h), r, db, selectedReceipts()); !errors.Is(err, usecase.ErrNotFound) {
			t.Fatal("partially revoked selection", err)
		}
		deny(t, r, firstsend.Deliver, picked.Message)
		deny(t, r, firstsend.Read, firstsend.Message{MessageID: picked.MessageID, ConversationID: picked.ConversationID})
		if _, err = employee.Prepare(testAuthority(h), r, db, req); !errors.Is(err, usecase.ErrNotFound) {
			t.Fatal("creator restriction", err)
		}
		deny(t, r, firstsend.Deliver, ab.Message)
		deny(t, r, firstsend.Read, ids)
		source("revoked")
	})
	dir.operator.State = "B"
	deny(t, r, firstsend.Read, read)
	if _, err := employee.Prepare(testAuthority(h), r, db, input); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatal("inactive retry", err)
	}

	dir.operator.State = "A"
	grant, err := h.sessions.signSession(sessionClaims{Ledger: "east", Operator: "worker", Grant: 1, ReadAB: true}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+grant.Token)
	r.Header.Set("X-CSRF-Token", h.sessions.csrfToken(grant.Token))
	deny(t, r, firstsend.Deliver, m)
	if _, err := employee.Prepare(testAuthority(h), r, db, input); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatal("offline retry", err)
	}
}

func testBrowserAB(t *testing.T, router http.Handler, auth, snapshot string) {
	get := func(suffix string, status int) []byte {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/sup/v_ab"+suffix, nil)
		req.Header.Set(browserLedgerHeader, "east")
		req.Header.Set(browserModelHeader, browserModelVersion)
		req.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: %d %s", suffix, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	const dates = "?from=20260102&to=20260102&pageSize=1"
	if snapshot == "revoked" {
		get(dates, 403)
		get("/4", 403)
		return
	}
	get(dates+"&supplierId=S1", 400)
	var matches []string
	suffix := dates
	for _, id := range []string{"4", "1"} {
		var list browserEnvelope[usecase.BrowserReceiptList]
		if err := json.Unmarshal(get(suffix, 200), &list); err != nil || len(list.Data.Rows) != 1 || list.Data.Rows[0].ID != id {
			t.Fatal(err, list)
		}
		var detail browserEnvelope[usecase.BrowserReceiptDetail]
		if err := json.Unmarshal(get("/"+id, 200), &detail); err != nil || detail.Data.ID != id || detail.Data.Type != "AB" {
			t.Fatal(err, detail)
		}
		var supplier string
		for _, section := range detail.Data.Sections {
			if section.Title == "物资头（金额为存储值）" && len(section.Rows) == 1 {
				row := section.Rows[0]
				if kind := row["eba_type"]; kind != nil && *kind == "B" && row["eba_id"] != nil {
					supplier = *row["eba_id"]
				}
			}
		}
		if supplier == "" {
			t.Fatal("missing supplier", id)
		}
		if supplier == "S1" {
			matches = append(matches, id)
		}
		if id == "1" || snapshot == "limited" {
			if list.Data.Next != nil {
				t.Fatal("unexpected next", id)
			}
			break
		}
		if list.Data.Next == nil || *list.Data.Next != id {
			t.Fatal("cursor", id)
		}
		suffix = dates + "&before=" + *list.Data.Next
	}
	if snapshot == "limited" {
		get("/1", 404)
		if len(matches) != 0 {
			t.Fatal("hidden supplier", matches)
		}
	} else if len(matches) != 1 || matches[0] != "1" {
		t.Fatal(matches)
	}
}
