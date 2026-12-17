package employee

import (
	"crypto/ed25519"
	"net/http"
	"time"

	"github.com/hansonyu183/oit-go/authority"
	"github.com/hansonyu183/oit-go/signedproof"
	"github.com/hansonyu183/zagent/integrations/oit/presence"
)

// Internal only. The host selects a fixed action and a dedicated channel key.
// Only the action and proof may leave OIT for the management adapter.
func SignPresence(h Authority, r *http.Request, purpose string, key ed25519.PrivateKey) (string, error) {
	if len(key) != ed25519.PrivateKeySize {
		return "", authority.ErrUnavailable
	}
	if !presence.ValidPurpose(purpose) {
		return "", authority.ErrInvalidInput
	}
	actor, err := h.OnlineActor(r)
	if err != nil {
		return "", err
	}
	now := time.Now().Unix()
	return signedproof.Sign(key, presence.Claims{
		Audience: presence.Audience, Purpose: purpose, Ledger: string(actor.Ledger), Operator: string(actor.Operator),
		Issued: now, Expires: now + presence.Lifetime,
	})
}
