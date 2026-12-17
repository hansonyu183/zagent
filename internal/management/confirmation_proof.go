package management

import (
	"encoding/json"
	"regexp"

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
