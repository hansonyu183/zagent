// Compiled only through a read-only test overlay in the pinned oit-go module.
package httpapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/hansonyu183/oit-go/internal/firstsend"
	"github.com/hansonyu183/oit-go/internal/identity"
	"github.com/hansonyu183/oit-go/internal/infra/postgres"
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
	session, err := h.sessions.issue(identity.Actor{Ledger: "trial", Operator: "worker"})
	check(err)
	r := ServiceRequest(http.MethodPost, "trial", "/", nil)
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
		m, err := h.prepareText(r, db, firstsend.Request{ClientRequestID: id, Entry: entry, Text: text, ConversationID: conversation})
		check(err)
		deliver, err := h.signMessage(r, db, key, firstsend.Deliver, m)
		check(err)
		read, err := h.signMessage(r, db, key, firstsend.Read, firstsend.Message{MessageID: m.MessageID, ConversationID: m.ConversationID})
		check(err)
		return signed{m, deliver, read}
	}
	const first = "首轮 cold-marker"
	const next = "续聊 hot-marker"
	m := prepare("one", "chat", first, "")
	data, err := json.Marshal([]signed{
		m, prepare("one", "business", first, ""),
		prepare("two", "business", next, m.Message.ConversationID), prepare("two", "chat", next, ""),
	})
	check(err)
	check(os.WriteFile(os.Getenv("ZA40_PREPARED"), data, 0600))
	if path := os.Getenv("ZA40_FRESH"); path != "" {
		data, err := json.Marshal(prepare("three", "chat", "fresh-marker", ""))
		check(err)
		check(os.WriteFile(path, data, 0600))
	}
}
