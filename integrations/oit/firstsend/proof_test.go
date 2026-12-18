package firstsend

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
	"time"
)

type vector struct {
	PublicKey, Ledger, Operator, Deliver, Read, WrongAudience, Fingerprint string
	Message                                                                Message
	Now                                                                    int64
}

func loadVector(t *testing.T, name string) (vector, []byte, time.Time) {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var v vector
	if err = json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	key, err := base64.RawURLEncoding.DecodeString(v.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return v, key, time.Unix(v.Now, 0)
}

func TestMessageVectors(t *testing.T) {
	v, key, now := loadVector(t, "message-v1")
	m := v.Message
	ids := Message{MessageID: m.MessageID, ConversationID: m.ConversationID}
	for _, tc := range []struct {
		proof, purpose string
		message        Message
	}{
		{v.Deliver, Deliver, m}, {v.Read, Read, ids},
	} {
		c, err := Verify(key, tc.proof, tc.purpose, tc.message, now)
		if err != nil || c.Ledger != v.Ledger || c.Operator != v.Operator {
			t.Fatal(tc.purpose, c, err)
		}
	}
	deny := func(proof, purpose string, m Message, at time.Time) {
		t.Helper()
		if c, err := Verify(key, proof, purpose, m, at); err == nil || c != (Claims{}) {
			t.Fatal("accepted invalid message proof")
		}
	}
	deny(v.WrongAudience, Deliver, m, now)
	deny(v.Deliver, Read, ids, now)
	deny(v.Read, Deliver, m, now)
	deny(v.Read, Read, ids, time.Unix(1800000060, 0))
	changed := m
	changed.Text += "!"
	deny(v.Deliver, Deliver, changed, now)
	changed = m
	changed.Entry = "chat"
	deny(v.Deliver, Deliver, changed, now)
	deny(v.Read, Read, Message{MessageID: m.ConversationID, ConversationID: m.ConversationID}, now)
	deny(v.Read, Read, Message{MessageID: m.MessageID, ConversationID: m.MessageID}, now)
}

func verifiedDelivery(t *testing.T, name string) (Message, func(Message)) {
	t.Helper()
	v, key, now := loadVector(t, name)
	m := v.Message
	c, err := Verify(key, v.Deliver, Deliver, m, now)
	if err != nil || c.Ledger != v.Ledger || c.Operator != v.Operator || c.Fingerprint != v.Fingerprint {
		t.Fatal(c, err)
	}
	return m, func(changed Message) {
		t.Helper()
		if _, err := Verify(key, v.Deliver, Deliver, changed, now); err == nil {
			t.Fatal("accepted changed context", changed.Context)
		}
	}
}

func TestABDocumentVector(t *testing.T) {
	m, deny := verifiedDelivery(t, "ab-document-v1")
	for _, doc := range []*Document{
		nil,
		{Ledger: "east", Type: "AB", Number: "AB-2"},
		{Ledger: "east", Type: "AA", Number: "AB-1"},
		{Ledger: "west", Type: "AB", Number: "AB-1"},
	} {
		m.Context.Document = doc
		deny(m)
	}
}

func TestABSelectionVector(t *testing.T) {
	m, deny := verifiedDelivery(t, "ab-selection-v1")
	rows := *m.Context.Selection
	a, b := rows[0], rows[1]
	changed := b
	changed.Number = "AB-3"
	for _, selection := range []Selection{{b, a}, {a}, {a, changed}, {a, a}} {
		m.Context.Selection = &selection
		deny(m)
	}
}

func TestPayableFiltersVector(t *testing.T) {
	m, deny := verifiedDelivery(t, "payable-filters-v1")
	f := *m.Context.Filters
	m.Context.Filters = nil
	deny(m)
	m.Context.Filters = &f
	f.DueThrough = "2026-02-01"
	deny(m)
	f.DueThrough = "2026-01-31"
	f.Supplier = "S2"
	deny(m)
}
