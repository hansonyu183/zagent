package management

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/principal"
)

// The fixture key is ephemeral and never leaves the test process.
func testChoices(t *testing.T) func(string, principal.Identity, string) string {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding
	t.Setenv("ZAGENT_CONFIRM_PUBLIC_KEY", enc.EncodeToString(public))
	return func(id string, actor principal.Identity, choice string) string {
		now := time.Now().Unix()
		data, err := json.Marshal(map[string]any{
			"aud": "zagent.management", "purpose": "channel.operation-confirmation.v1",
			"channel": actor.Channel, "subject": actor.Subject, "confirmationId": id, "choice": choice,
			"iat": now, "exp": now + 60,
		})
		if err != nil {
			t.Fatal(err)
		}
		payload := enc.EncodeToString(data)
		return payload + "." + enc.EncodeToString(ed25519.Sign(private, []byte(payload)))
	}
}

func TestConfirmationVector(t *testing.T) {
	sign := testChoices(t)
	id := "12345678-abcd-4000-8000-123456789012"
	user := principal.Identity{Channel: "chat", Subject: "alice"}
	now := time.Now().Unix()
	for _, choice := range []string{"approved", "rejected"} {
		proof := sign(id, user, choice)
		key := os.Getenv("ZAGENT_CONFIRM_PUBLIC_KEY")
		c, err := verifyChoice(key, id, proof, now+1)
		if err != nil || c.Choice != choice || c.Subject != user.Subject || c.Channel != user.Channel {
			t.Fatal(err)
		}
		for _, at := range []int64{now - 1, now + 61} {
			if _, err := verifyChoice(key, id, proof, at); err == nil {
				t.Fatal("bad time")
			}
		}
		if _, err := verifyChoice(key, id, proof+"a", now); err == nil {
			t.Fatal("tampering")
		}
	}
}
