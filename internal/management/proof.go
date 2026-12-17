package management

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"unicode/utf8"

	hostapi "github.com/hansonyu183/zagent/internal/endpoint"
	"github.com/hansonyu183/zagent/internal/governance"
)

func proofKey(publicKey string) (ed25519.PublicKey, error) {
	encoding := base64.RawURLEncoding.Strict()
	key, err := encoding.DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize || strings.ContainsAny(publicKey, "\r\n") {
		return nil, governance.Forbidden
	}
	return key, nil
}

func signedPayload(publicKey, proof string) ([]byte, error) {
	key, err := proofKey(publicKey)
	if err != nil || len(proof) > hostapi.ProofLimit || strings.ContainsAny(proof, "\r\n") {
		return nil, governance.Forbidden
	}
	encoding := base64.RawURLEncoding.Strict()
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
