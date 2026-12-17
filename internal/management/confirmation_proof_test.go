package management

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/oit"
)

// The fixture key is ephemeral and never leaves the test process.
func testChoices(t *testing.T) func(string, oit.Identity, string) string {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding
	t.Setenv("ZAGENT_CONFIRM_PUBLIC_KEY", enc.EncodeToString(public))
	return func(id string, actor oit.Identity, choice string) string {
		now := time.Now().Unix()
		data, err := json.Marshal(map[string]any{
			"aud": "zagent.management", "purpose": "oit.operation-confirmation.v1",
			"ledger": actor.Ledger, "operator": actor.Operator, "confirmationId": id, "choice": choice,
			"iat": now, "exp": now + 60,
		})
		if err != nil {
			t.Fatal(err)
		}
		payload := enc.EncodeToString(data)
		return payload + "." + enc.EncodeToString(ed25519.Sign(private, []byte(payload)))
	}
}

// Use the upstream fixture directly, without installing its key in management.
func TestConfirmationVector(t *testing.T) {
	path := os.Getenv("OIT_CONFIRM_VECTOR")
	if path == "" {
		t.Skip("see docs/management.md")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		PublicKey, Ledger, Operator, ConfirmationID     string
		Approved, Rejected, WrongAudience, WrongPurpose string
		Now                                             int64
	}
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	for choice, proof := range map[string]string{"approved": v.Approved, "rejected": v.Rejected} {
		c, err := verifyChoice(v.PublicKey, v.ConfirmationID, proof, v.Now)
		if err != nil || c.Choice != choice || c.Ledger != v.Ledger || c.Operator != v.Operator {
			t.Fatalf("%s vector failed", choice)
		}
	}
	payload, _, _ := strings.Cut(v.Approved, ".")
	_, sig, _ := strings.Cut(v.Rejected, ".")
	for _, bad := range []struct {
		proof string
		at    int64
	}{
		{v.WrongAudience, v.Now}, {v.WrongPurpose, v.Now}, {payload + "." + sig, v.Now},
		{v.Approved, v.Now + 60}, {v.Approved, v.Now - 61},
	} {
		if c, err := verifyChoice(v.PublicKey, v.ConfirmationID, bad.proof, bad.at); err == nil || c != (employeeChoice{}) {
			t.Fatal("invalid proof accepted")
		}
	}
}
