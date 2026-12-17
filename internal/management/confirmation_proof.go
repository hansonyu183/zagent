package management

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
)

// oit-go employee-confirmation v1. The employee proof binds the original
// confirmation ID, never the operation or the caller's current authority.
type employeeChoice struct {
	Audience string `json:"aud"`
	Purpose  string `json:"purpose"`
	oit.Identity
	ID      string `json:"confirmationId"`
	Choice  string `json:"choice"`
	Issued  int64  `json:"iat"`
	Expires int64  `json:"exp"`
}

var confirmationID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func signedPayload(publicKey, proof string) ([]byte, error) {
	encoding := base64.RawURLEncoding.Strict()
	key, err := encoding.DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize || strings.ContainsAny(publicKey, "\r\n") || len(proof) > 2048 || strings.ContainsAny(proof, "\r\n") {
		return nil, governance.Forbidden
	}
	payload, encoded, ok := strings.Cut(proof, ".")
	signature, err := encoding.DecodeString(encoded)
	if !ok || err != nil || !ed25519.Verify(key, []byte(payload), signature) {
		return nil, governance.Forbidden
	}
	raw, err := encoding.DecodeString(payload)
	if err != nil || !utf8.Valid(raw) {
		return nil, governance.Forbidden
	}
	return raw, nil
}

func validProofTime(issued, expires, now int64) bool {
	return issued > 0 && issued <= now && now < expires && expires-issued <= 60
}

func verifyChoice(publicKey, id, proof string, now int64) (employeeChoice, error) {
	raw, err := signedPayload(publicKey, proof)
	var c employeeChoice
	if err != nil || json.Unmarshal(raw, &c) != nil ||
		c.Audience != "zagent.management" || c.Purpose != "oit.operation-confirmation.v1" ||
		c.Ledger == "" || c.Operator == "" || c.ID != id || !confirmationID.MatchString(id) ||
		(c.Choice != "approved" && c.Choice != "rejected") ||
		!validProofTime(c.Issued, c.Expires, now) {
		return employeeChoice{}, governance.Forbidden
	}
	return c, nil
}
