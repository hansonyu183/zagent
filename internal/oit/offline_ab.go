package oit

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

type ABDecision string

const (
	ABAllow      ABDecision = "allow"
	ABDeny       ABDecision = "deny"
	ABUnverified ABDecision = "unverified"
)

// CheckOfflineAB is a synchronous check inside the trusted tool service.
// Only ABAllow for this call permits proceeding. Never persist or replay it.
func (s *Service) CheckOfflineAB(ctx context.Context, agent, ledger, expectedOperator, number string) ABDecision {
	for _, v := range []string{agent, ledger, expectedOperator, number} {
		if strings.TrimSpace(v) == "" {
			return ABUnverified
		}
	}
	id := Identity{Ledger: ledger, Operator: expectedOperator}
	// Reject a different owner before reading any business data.
	owner, err := s.Lookup(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ABDeny
	}
	if err != nil {
		return ABUnverified
	}
	if !owner.Bound || owner.Agent != agent {
		return ABDeny
	}

	// One explicit ledger and no session force fresh offline exchange, identity,
	// AB permission and record-scope checks. Discard all returned business fields.
	rows, err := s.Receipts(ctx, Request{Agent: agent, Ledgers: []string{ledger}}, number)
	if errors.Is(err, ErrDenied) {
		return ABDeny
	}
	if errors.Is(err, ErrOffline) {
		// Exchange failures alone do not distinguish revocation from an outage.
		state, statusErr := s.GrantStatus(ctx, Binding{Agent: agent, Identity: id})
		if statusErr == nil && state == "revoked" {
			return ABDeny
		}
	}
	if err != nil || len(rows) != 1 || rows[0].Source != id || ctx.Err() != nil {
		return ABUnverified
	}
	return ABAllow
}
