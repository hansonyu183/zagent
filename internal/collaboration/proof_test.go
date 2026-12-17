package collaboration

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/oit"
)

func TestIntentVectors(t *testing.T) {
	path := os.Getenv("ZA51_VECTOR")
	if path == "" {
		t.Skip("run tests/management/collaboration.sh intent")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		PublicKey, Ledger, Operator, RequestID, ShownSHA256                   string
		Now                                                                   int64
		Shown                                                                 Request
		Approved, Rejected, Revoked, WrongPurpose, WrongAudience, WrongAction string
	}
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	key, err := base64.RawURLEncoding.DecodeString(v.PublicKey)
	if err != nil || v.Shown.digest() != v.ShownSHA256 {
		t.Fatal("vector setup")
	}
	for action, proof := range map[string]string{"approved": v.Approved, "rejected": v.Rejected, "revoked": v.Revoked} {
		got, err := verifyIntent(key, proof, v.Shown, v.Now)
		if err != nil || got != (Intent{Employee: oit.Identity{Ledger: v.Ledger, Operator: v.Operator}, RequestID: v.RequestID, Shown: v.Shown, Action: action}) {
			t.Fatal(action, err)
		}
	}
	changed := v.Shown
	changed.Responder = "another"
	if _, err := verifyIntent(key, v.Approved, changed, v.Now); err == nil {
		t.Fatal("accepted changed responder")
	}
	for _, proof := range []string{v.WrongPurpose, v.WrongAudience, v.WrongAction, v.Approved + "A"} {
		if _, err := verifyIntent(key, proof, v.Shown, v.Now); err == nil {
			t.Fatal("accepted invalid proof")
		}
	}
	if _, err := verifyIntent(key, v.Approved, v.Shown, v.Now+60); err == nil {
		t.Fatal("expired proof")
	}
}
