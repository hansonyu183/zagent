package channel_test

import (
	"crypto/ed25519"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/integrations/oit"
	"github.com/hansonyu183/zagent/integrations/oit/presence"
)

func TestEmployeePresence(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := server(t, "east", "east", false)
	r := online(t, h, "east", "worker")
	for _, action := range []string{presence.Status, presence.Wake, presence.Wake} {
		proof, err := employee.SignPresence(h, r, action, key)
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
		if proof, err := employee.SignPresence(h, r, action, key); err == nil || proof != "" {
			t.Fatal("unexpected presence proof", action)
		}
	}
	deny("deliver")
	state(t, "B")
	deny(presence.Wake)
	state(t, "A")
	r.Header.Del("X-CSRF-Token")
	deny(presence.Status)
	r.Header.Set("X-CSRF-Token", "invalid")
	deny(presence.Wake)
}
