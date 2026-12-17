package channel_test

import (
	"crypto/ed25519"
	"errors"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/integrations/oit"
	"github.com/hansonyu183/zagent/integrations/oit/authority"
	"github.com/hansonyu183/zagent/integrations/oit/firstsend"
)

func TestFirstSend(t *testing.T) {
	socket := os.Getenv("OIT_TEST_FIRSTSEND_SOCKET")
	if socket == "" {
		t.Skip("run tests/firstsend/run.sh")
	}
	db := database(t, "dbname=postgres")
	h, base := server(t, "east", "east", true)
	r := online(t, h, "east", "worker")
	input := firstsend.Request{ClientRequestID: "one", Entry: "chat", Text: "核对收货"}
	var messages [2]firstsend.Prepared
	var won [2]bool
	var wg sync.WaitGroup
	for i, entry := range []string{"chat", "business"} {
		wg.Go(func() {
			req := input
			req.Entry = entry
			m, err := employee.Prepare(h, r, db, req)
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
	other, err := employee.Prepare(h, online(t, h, "east", "manager"), db, input)
	if err != nil || other.MessageID == m.MessageID || other.ConversationID == m.ConversationID {
		t.Fatal(other, err)
	}
	changed := input
	changed.Text += "!"
	if _, err := employee.Prepare(h, r, db, changed); !errors.Is(err, authority.ErrConflict) {
		t.Fatal("changed text", err)
	}
	changed = input
	changed.ConversationID = other.ConversationID
	if _, err := employee.Prepare(h, r, db, changed); !errors.Is(err, authority.ErrConflict) {
		t.Fatal("changed conversation", err)
	}
	next := firstsend.Request{ClientRequestID: "two", Entry: "business", ConversationID: m.ConversationID, Text: "继续"}
	follow, err := employee.Prepare(h, r, db, next)
	if err != nil || follow.MessageID == m.MessageID || follow.ConversationID != m.ConversationID {
		t.Fatal(follow, err)
	}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	read := firstsend.Message{MessageID: m.MessageID, ConversationID: m.ConversationID}
	for purpose, msg := range map[string]firstsend.Message{firstsend.Deliver: m, firstsend.Read: read} {
		proof, err := employee.Sign(h, r, db, key, purpose, msg)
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
		if proof, err := employee.Sign(h, req, db, key, purpose, msg); err == nil || proof != "" {
			t.Fatal("unexpected message proof", purpose)
		}
	}
	altered := m
	altered.Text += "!"
	deny(t, r, firstsend.Deliver, altered)
	deny(t, online(t, h, "east", "manager"), firstsend.Read, read)
	deny(t, r, firstsend.Read, firstsend.Message{MessageID: m.MessageID, ConversationID: other.ConversationID})
	t.Run("AB reference", func(t *testing.T) {
		originalHost, originalRequest := h, r
		defer func() { h, r = originalHost, originalRequest }()
		revision, queryID := testPayableBrowser(t, base, r, "", "")
		t.Run("dispatch", func(t *testing.T) { testDispatch(t, db, h, r) })
		filtered := payableRequest()
		original, err := employee.Prepare(h, r, db, filtered)
		if err != nil {
			t.Fatal(err)
		}
		f := filtered.Context.Filters
		f.Supplier = "S2"
		if _, err = employee.Prepare(h, r, db, filtered); !errors.Is(err, authority.ErrConflict) {
			t.Fatal("changed supplier", err)
		}
		f.Supplier = "S1"
		f.DueThrough = "2026-02-30"
		if _, err = employee.Prepare(h, r, db, filtered); !errors.Is(err, authority.ErrInvalidInput) {
			t.Fatal("invalid due date", err)
		}
		f.DueThrough = "2026-01-31"
		f.Ledger = "west"
		if _, err = employee.Prepare(h, r, db, filtered); !errors.Is(err, authority.ErrInvalidInput) {
			t.Fatal("cross-ledger filters", err)
		}

		doc := firstsend.Document{Ledger: "east", Type: "AB", Number: "AB-1"}
		req := firstsend.Request{ClientRequestID: "receipt", Entry: "business", Text: "核对收货", Context: firstsend.Context{Document: &doc}}
		if _, err := employee.Prepare(h, online(t, h, "east", "sourceonly"), db, req); !errors.Is(err, authority.ErrForbidden) {
			t.Fatal("missing AB read permission", err)
		}
		ab, err := employee.Prepare(h, r, db, req)
		if err != nil {
			t.Fatal(err)
		}
		req.Entry = "chat"
		retry, err := employee.Prepare(h, r, db, req)
		if err != nil || retry.MessageID != ab.MessageID || retry.Entry != "business" || *retry.Context.Document != doc {
			t.Fatal(retry, err)
		}
		ids := firstsend.Message{MessageID: ab.MessageID, ConversationID: ab.ConversationID}
		for purpose, msg := range map[string]firstsend.Message{firstsend.Deliver: ab.Message, firstsend.Read: ids} {
			proof, err := employee.Sign(h, r, db, key, purpose, msg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = firstsend.Verify(pub, proof, purpose, msg, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		doc.Number = "AB-2"
		if _, err = employee.Prepare(h, r, db, req); !errors.Is(err, authority.ErrConflict) {
			t.Fatal("swapped AB", err)
		}
		swapped := ab.Message
		swapped.Context = req.Context
		deny(t, r, firstsend.Deliver, swapped)
		doc.Number = "AB-1"
		doc.Ledger = "west"
		if _, err = employee.Prepare(h, r, db, req); !errors.Is(err, authority.ErrInvalidInput) {
			t.Fatal("ledger mismatch", err)
		}
		doc.Ledger = "east"
		selected := selectedReceipts()
		picked, err := employee.Prepare(h, r, db, selected)
		if err != nil {
			t.Fatal(err)
		}
		rows := *selected.Context.Selection
		rows[0], rows[1] = rows[1], rows[0]
		if _, err = employee.Prepare(h, r, db, selected); !errors.Is(err, authority.ErrConflict) {
			t.Fatal("changed order", err)
		}
		rows[1].Ledger = "west"
		if _, err = employee.Prepare(h, r, db, selected); !errors.Is(err, authority.ErrInvalidInput) {
			t.Fatal("mixed ledgers", err)
		}
		rows[1].Ledger = "east"
		rows[1].Number = "AB-1"
		if _, err = employee.Prepare(h, r, db, selected); !errors.Is(err, authority.ErrForbidden) {
			t.Fatal("wrong number for ID", err)
		}

		h, base = server(t, "east", "limited", true)
		r = online(t, h, "east", "worker")
		testPayableBrowser(t, base, r, revision, queryID)
		if _, err = employee.Prepare(h, r, db, payableRequest()); !errors.Is(err, authority.ErrForbidden) {
			t.Fatal("payable access restricted", err)
		}
		deny(t, r, firstsend.Deliver, original.Message)
		deny(t, r, firstsend.Read, firstsend.Message{MessageID: original.MessageID, ConversationID: original.ConversationID})
		if _, err = h.ReceiptNumber(r.Context(), picked.Actor, "", "AB-2"); err != nil {
			t.Fatal("first selected row still visible", err)
		}
		if _, err = employee.Prepare(h, r, db, selectedReceipts()); !errors.Is(err, authority.ErrUnavailable) {
			t.Fatal("partially revoked selection", err)
		}
		deny(t, r, firstsend.Deliver, picked.Message)
		deny(t, r, firstsend.Read, firstsend.Message{MessageID: picked.MessageID, ConversationID: picked.ConversationID})
		if _, err = employee.Prepare(h, r, db, req); !errors.Is(err, authority.ErrUnavailable) {
			t.Fatal("creator restriction", err)
		}
		deny(t, r, firstsend.Deliver, ab.Message)
		deny(t, r, firstsend.Read, ids)
		h, _ = server(t, "east", "revoked", true)
		r = online(t, h, "east", "worker")
		deny(t, r, firstsend.Deliver, ab.Message)
	})
	state(t, "B")
	deny(t, r, firstsend.Read, read)
	if _, err := employee.Prepare(h, r, db, input); !errors.Is(err, authority.ErrForbidden) {
		t.Fatal("inactive retry", err)
	}

	state(t, "A")
	r.Header.Set("Authorization", "Bearer invalid")
	deny(t, r, firstsend.Deliver, m)
	if _, err := employee.Prepare(h, r, db, input); !errors.Is(err, authority.ErrForbidden) {
		t.Fatal("offline retry", err)
	}
}
