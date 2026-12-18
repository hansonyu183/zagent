package management

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"

	"github.com/hansonyu183/zagent/integrations/oit/signedproof"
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
	if err != nil {
		return nil, err
	}
	raw := signedproof.Payload(key, proof)
	if raw == nil {
		return nil, governance.Forbidden
	}
	return raw, nil
}

func validProofTime(issued, expires, now int64) bool {
	return issued > 0 && issued <= now && now < expires && expires-issued <= hostapi.ChoiceLifetime
}
