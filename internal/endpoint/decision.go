package endpoint

import (
	"context"
	"io"
	"regexp"
	"strings"
)

var ConfirmationID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// ReadDecision accepts only the original confirmation UUID and signed proof.
// No choice, employee, execution key or evidence can accompany the frame.
func ReadDecision(r io.Reader) (string, string, bool) {
	raw, err := io.ReadAll(io.LimitReader(r, 36+1+ProofLimit+1))
	id, proof, ok := strings.Cut(string(raw), " ")
	return id, proof, err == nil && ok && ConfirmationID.MatchString(id) && len(proof) <= ProofLimit && envelope.MatchString(proof)
}

// SubmitDecision acknowledges recording only. Lost responses must be reconciled.
func SubmitDecision(ctx context.Context, r io.Reader) error {
	id, proof, ok := ReadDecision(r)
	if !ok {
		return unavailable
	}
	out, err := exchange(ctx, "ZAGENT_DECISION_SOCKET", id+" "+proof)
	if out != "recorded" {
		return unavailable
	}
	return err
}

const (
	ChoiceAudience = "zagent.management"
	ChoicePurpose  = "channel.operation-confirmation.v1"
	ChoiceLifetime = 60 // seconds
)

type EmployeeChoice struct {
	Audience string `json:"aud"`
	Purpose  string `json:"purpose"`
	Channel  string `json:"channel"`
	Subject  string `json:"subject"`
	ID       string `json:"confirmationId"`
	Choice   string `json:"choice"`
	Issued   int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

func ValidChoice(id, choice string) bool {
	return ConfirmationID.MatchString(id) && (choice == "approved" || choice == "rejected")
}
