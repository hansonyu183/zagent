package authority

import (
	"crypto/ed25519"
	"net/http"
	"time"

	"github.com/hansonyu183/zagent/integrations/oit/signedproof"
	"github.com/hansonyu183/zagent/internal/endpoint"
)

type EmployeeAction struct{ ID, Choice, Password string }

func (c Client) SignConfirmation(r *http.Request, action EmployeeAction, key ed25519.PrivateKey) (string, error) {
	if len(key) != ed25519.PrivateKeySize || !endpoint.ValidChoice(action.ID, action.Choice) {
		return "", ErrInvalidInput
	}
	who, err := c.OnlineActor(r)
	if err != nil {
		return "", err
	}
	_, fresh, err := c.Login(r.Context(), who.Ledger, who.Operator, action.Password)
	if err != nil || fresh != who {
		return "", ErrForbidden
	}
	now := time.Now().Unix()
	return signedproof.Sign(key, endpoint.EmployeeChoice{Audience: endpoint.ChoiceAudience, Purpose: endpoint.ChoicePurpose, Ledger: who.Ledger, Operator: who.Operator, ID: action.ID, Choice: action.Choice, Issued: now, Expires: now + endpoint.ChoiceLifetime})
}
