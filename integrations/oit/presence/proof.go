// Package presence defines self-only channel status and wake proofs.
// It has no Agent selector, message, session or approval fields.
package presence

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"time"

	"github.com/hansonyu183/zagent/integrations/oit/signedproof"
)

const (
	Status   = "status"
	Wake     = "wake"
	Audience = "zagent.management.oit-presence.v1"
	Lifetime = 60 // seconds
)

type Claims struct {
	Audience string `json:"aud"`
	Purpose  string `json:"purpose"`
	Ledger   string `json:"ledger"`
	Operator string `json:"operator"`
	Issued   int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

func ValidPurpose(purpose string) bool { return purpose == Status || purpose == Wake }

var errInvalid = errors.New("invalid OIT presence proof")

// Verify takes the expected action from the trusted operation, not the proof.
// D must resolve the current employee binding independently on every request.
func Verify(key ed25519.PublicKey, proof, purpose string, now time.Time) (Claims, error) {
	var raw json.RawMessage
	if !ValidPurpose(purpose) || !signedproof.Decode(key, proof, &raw) {
		return Claims{}, errInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var c Claims
	if dec.Decode(&c) != nil || c.Audience != Audience || c.Purpose != purpose ||
		c.Ledger == "" || c.Operator == "" || c.Issued <= 0 || c.Issued > now.Unix() || c.Expires <= now.Unix() || c.Expires-c.Issued > Lifetime {
		return Claims{}, errInvalid
	}
	return c, nil
}
