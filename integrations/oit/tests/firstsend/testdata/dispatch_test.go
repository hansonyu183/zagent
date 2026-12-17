package httpapi

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hansonyu183/oit-go/internal/identity"
	"github.com/hansonyu183/zagent/integrations/oit"
	"github.com/hansonyu183/zagent/integrations/oit/firstsend"
	"github.com/hansonyu183/zagent/integrations/oit/presence"
)

// In-process receiver. Forget all replies on process restart to exercise
// unknown outcomes independently of the durable OIT mapping.
type localEntry struct {
	t     *testing.T
	key   ed25519.PublicKey
	calls []string
	saved employee.ChannelReceipt
}

func (a *localEntry) verify(purpose string, m firstsend.Message, proof string) {
	c, err := firstsend.Verify(a.key, proof, purpose, m, time.Now())
	if err != nil || c.Ledger != "east" || c.Operator != "worker" {
		a.t.Fatal(c, err)
	}
	a.calls = append(a.calls, purpose)
}

func (a *localEntry) Deliver(_ context.Context, m firstsend.Message, proof string) (employee.ChannelReceipt, error) {
	a.verify(firstsend.Deliver, m, proof)
	a.saved = employee.ChannelReceipt{MessageID: m.MessageID, ConversationID: m.ConversationID, State: "completed", Reply: "local answer"}
	if rows := m.Context.Selection; rows != nil {
		if len(*rows) != 2 || (*rows)[0].Number != "AB-2" || (*rows)[1].Number != "AB-1" {
			a.t.Fatal(rows)
		}
	}
	if m.Context.Document != nil {
		if m.Entry != "business" || m.Context.Document.Number != "AB-1" {
			a.t.Fatal(m)
		}
		return employee.ChannelReceipt{}, employee.ErrDeliveryUnknown
	}
	return a.saved, nil
}

func (a *localEntry) Read(_ context.Context, id, conversation, proof string) (employee.ChannelReceipt, error) {
	a.verify(firstsend.Read, firstsend.Message{MessageID: id, ConversationID: conversation}, proof)
	if a.saved.MessageID != id || a.saved.ConversationID != conversation {
		return employee.ChannelReceipt{}, employee.ErrDeliveryUnknown
	}
	return a.saved, nil
}

func selectedReceipts() firstsend.Request {
	return firstsend.Request{Entry: "business", ClientRequestID: "picked", Text: "核对所选收货", Context: firstsend.Context{Selection: &firstsend.Selection{
		{ID: "4", Document: firstsend.Document{Ledger: "east", Type: "AB"}},
		{ID: "1", Document: firstsend.Document{Ledger: "east", Type: "AB", Number: "AB-1"}},
	}}}
}

func payableRequest() firstsend.Request {
	return firstsend.Request{Entry: "business", ClientRequestID: "payable", Text: "核对应付", Context: firstsend.Context{Filters: &firstsend.PayableFilters{
		Ledger: "east", Report: "ds_012", Supplier: "S1", DueThrough: "2026-01-31",
	}}}
}

func payableBody(revision string) string {
	return `{"revision":"` + revision + `","executionId":"test","parameters":{"supplier":{"checked":true,"value":"S1"},"due_through":{"checked":true,"value":"2026-01-31"}}}`
}

func TestPayableFilterSource(t *testing.T) {
	_, revision := payableDefinition()
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payableBody(revision)))
	r.Header.Set("Content-Type", "application/json")
	q, err := payableInput(httptest.NewRecorder(), r)
	f := payableRequest().Context.Filters
	if err != nil || !q.DueOnly || q.AsOf != f.DueThrough || q.Supplier != f.Supplier {
		t.Fatal(q, err)
	}
}

func testPayableBrowser(t *testing.T, h api, online *http.Request, priorQuery string) string {
	router := New(Dependencies{SessionKey: h.sessions.key, Routing: h.routing, Reports: h.reports, PartyLedgers: h.partyLedgers, BrowserDirectories: h.browserDirectories})
	call := func(method, op, body, csrf string, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/rep_ds/ds_ds_012/"+op, strings.NewReader(body))
		req.Header.Set(browserLedgerHeader, "east")
		req.Header.Set(browserModelHeader, browserModelVersion)
		req.Header.Set("Authorization", online.Header.Get("Authorization"))
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: %d %s", op, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	csrf := online.Header.Get("X-CSRF-Token")
	_, rev := payableDefinition()
	if priorQuery != "" {
		call("GET", "initialize", "", "", 403)
		call("POST", "query", payableBody(rev), csrf, 403)
		call("GET", "results?page=1&queryId="+priorQuery, "", "", 403)
		return ""
	}
	var init browserEnvelope[struct{ Revision string }]
	if json.Unmarshal(call("GET", "initialize", "", "", 200), &init) != nil || init.Data.Revision != rev {
		t.Fatal("unexpected revision")
	}
	body := payableBody(init.Data.Revision)
	call("POST", "query", body, "", 403)
	var result browserEnvelope[struct {
		QueryID  string
		RowCount int
		Rows     []map[string]string
		Totals   map[string]string
	}]
	if err := json.Unmarshal(call("POST", "query", body, csrf, 200), &result); err != nil {
		t.Fatal(err)
	}
	d := result.Data
	if result.Code != 0 || d.QueryID == "" || d.RowCount != 1 || len(d.Rows) != 1 || d.Rows[0]["billId"] != "1" || d.Rows[0]["dueDate"] != "20260131" || d.Totals["balance"] != "10.0000" {
		t.Fatal(d)
	}
	call("GET", "results?page=1&queryId="+d.QueryID, "", "", 200)
	return d.QueryID
}

func testDispatch(t *testing.T, db *sql.DB, h api, r *http.Request) {
	deps := testAuthority(h)
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	a := &localEntry{t: t, key: pub}
	ready := true
	c := employee.Channel{DB: db, MessageKey: key, Probe: func(_ context.Context, actor identity.Actor) (employee.AgentEntry, error) {
		if actor.Ledger != "east" || actor.Operator != "worker" {
			t.Fatal(actor)
		}
		a.calls = append(a.calls, "probe")
		if !ready {
			return nil, nil
		}
		return a, nil
	}}
	run := func(req firstsend.Request, want string, wantErr error) employee.ChannelReceipt {
		t.Helper()
		a.calls = nil
		got, err := c.Dispatch(r, deps, req)
		if !errors.Is(err, wantErr) || strings.Join(a.calls, ",") != want || got.MessageID == "" || got.ConversationID == "" {
			t.Fatal(got, err, a.calls)
		}
		if err == nil && got.Reply != "local answer" || err != nil && got.Reply != "" {
			t.Fatal(got)
		}
		return got
	}
	chat := firstsend.Request{ClientRequestID: "hot", Entry: "chat", Text: "hello"}
	business := firstsend.Request{ClientRequestID: "cold", Entry: "business", Text: "核对收货", Context: firstsend.Context{Document: &firstsend.Document{Ledger: "east", Type: "AB", Number: "AB-1"}}}
	if os.Getenv("OIT_FIRSTSEND_PASS") == "retry" {
		run(payableRequest(), "probe,read", employee.ErrDeliveryUnknown)
		run(selectedReceipts(), "probe,read", employee.ErrDeliveryUnknown)
		run(chat, "probe,read", employee.ErrDeliveryUnknown)
		run(business, "probe,read", employee.ErrDeliveryUnknown)
		return
	}
	filtered := payableRequest()
	first := run(filtered, "probe,deliver", nil)
	filtered.Entry = "chat"
	if got := run(filtered, "probe,read", nil); got != first {
		t.Fatal("changed filter receipt", got)
	}
	picked := selectedReceipts()
	original := run(picked, "probe,deliver", nil)
	picked.Entry = "chat"
	if got := run(picked, "probe,read", nil); got != original {
		t.Fatal("changed selection receipt", got)
	}
	run(chat, "probe,deliver", nil)
	ready = false
	presencePub, presenceKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	c.PresenceKey = presenceKey
	reachable := false
	c.Manage = func(_ context.Context, purpose, proof string) (employee.EntryState, error) {
		claims, err := presence.Verify(presencePub, proof, purpose, time.Now())
		if err != nil || claims.Ledger != "east" || claims.Operator != "worker" {
			t.Fatal(claims, err)
		}
		a.calls = append(a.calls, purpose)
		if purpose == presence.Status {
			return employee.EntrySleeping, nil
		}
		ready = reachable
		return employee.EntryReady, nil
	}
	pending := run(business, "probe,status,wake,probe", employee.ErrEntryPending)
	reachable = true
	recovered := run(business, "probe,status,wake,probe,deliver,read", nil)
	business.Entry = "chat"
	retry := run(business, "probe,read", nil)
	if pending.MessageID != recovered.MessageID || pending.ConversationID != recovered.ConversationID || retry != recovered {
		t.Fatal(pending, recovered, retry)
	}
}
