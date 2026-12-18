package management

import (
	"encoding/json"

	hostapi "github.com/hansonyu183/zagent/internal/endpoint"
	"github.com/hansonyu183/zagent/internal/governance"
)

type employeeChoice = hostapi.EmployeeChoice

func verifyChoice(publicKey, id, proof string, now int64) (employeeChoice, error) {
	raw, err := signedPayload(publicKey, proof)
	var c employeeChoice
	if err != nil || json.Unmarshal(raw, &c) != nil ||
		c.Audience != hostapi.ChoiceAudience || c.Purpose != hostapi.ChoicePurpose ||
		c.Channel == "" || c.Subject == "" || c.ID != id || !hostapi.ValidChoice(id, c.Choice) ||
		!validProofTime(c.Issued, c.Expires, now) {
		return employeeChoice{}, governance.Forbidden
	}
	return c, nil
}
