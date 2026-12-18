// Package signedproof shares wire encoding only. Callers own distinct keys,
// audiences, purposes and claim validation.
package signedproof

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/hansonyu183/zagent/internal/endpoint"
)

func Sign(key ed25519.PrivateKey, claims any) (string, error) {
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	signature := ed25519.Sign(key, []byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

func Decode(key ed25519.PublicKey, proof string, claims any) bool {
	raw := Payload(key, proof)
	return raw != nil && json.Unmarshal(raw, claims) == nil
}

func Payload(key ed25519.PublicKey, proof string) []byte {
	if len(key) != ed25519.PublicKeySize || len(proof) > endpoint.ProofLimit || strings.ContainsAny(proof, "\r\n") {
		return nil
	}
	payload, sig, ok := strings.Cut(proof, ".")
	if !ok {
		return nil
	}
	encoding := base64.RawURLEncoding.Strict()
	signature, err := encoding.DecodeString(sig)
	if err != nil || !ed25519.Verify(key, []byte(payload), signature) {
		return nil
	}
	raw, err := encoding.DecodeString(payload)
	if err != nil || !utf8.Valid(raw) {
		return nil
	}
	return raw
}
