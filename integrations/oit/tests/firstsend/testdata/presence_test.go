package httpapi

import (
	"bytes"
	"crypto/ed25519"
	"net/http"
	"testing"
	"time"

	"github.com/hansonyu183/oit-go/internal/identity"
	"github.com/hansonyu183/zagent/integrations/oit"
	"github.com/hansonyu183/zagent/integrations/oit/presence"
)

func TestEmployeePresence(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := &sourceOperatorDirectory{operator: identity.Operator{ID: "worker", State: "A"}}
	h := api{authenticator: identity.NewAuthenticator(dir), sessions: sessions{key: bytes.Repeat([]byte{1}, 32)}}
	session, err := h.sessions.issue(identity.Actor{Ledger: "east", Operator: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	r := ServiceRequest(http.MethodPost, "east", "/", nil)
	r.Header.Set("Authorization", "Bearer "+session.Token)
	r.Header.Set("X-CSRF-Token", session.CSRFToken)
	for _, action := range []string{presence.Status, presence.Wake, presence.Wake} {
		proof, err := employee.SignPresence(testAuthority(h), r, action, key)
		if err != nil {
			t.Fatal(err)
		}
		c, err := presence.Verify(pub, proof, action, time.Now())
		if err != nil || c.Ledger != "east" || c.Operator != "worker" || c.Expires-c.Issued != 60 {
			t.Fatal(c, err)
		}
	}
	deny := func(action string) {
		t.Helper()
		if proof, err := employee.SignPresence(testAuthority(h), r, action, key); err == nil || proof != "" {
			t.Fatal("unexpected presence proof", action)
		}
	}
	deny("deliver")
	dir.operator.State = "B"
	deny(presence.Wake)
	dir.operator.State = "A"
	r.Header.Del("X-CSRF-Token")
	deny(presence.Status)
	grant, err := h.sessions.signSession(sessionClaims{Ledger: "east", Operator: "worker", Grant: 1, ReadAB: true}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+grant.Token)
	r.Header.Set("X-CSRF-Token", h.sessions.csrfToken(grant.Token))
	deny(presence.Wake)
}
