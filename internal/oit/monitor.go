package oit

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
)

// PayableMatch invokes payable-monitor-v1 without either principal's session.
// The result is for the current claim only and never grants delivery.
func (s *Service) PayableMatch(ctx context.Context, m, r Binding, plan, key, credential string) (bool, error) {
	caller, e := hex.DecodeString(key)
	secret, f := hex.DecodeString(credential)
	if e != nil || f != nil || len(caller) < 32 || len(secret) < 32 || bytes.Equal(caller, secret) || m.Ledger == "" || m.Ledger != r.Ledger || m.Agent == r.Agent || m.Operator == r.Operator || m.Agent == "" || m.Operator == "" || r.Agent == "" || r.Operator == "" || plan == "" {
		return false, ErrDenied
	}
	data, err := json.Marshal(map[string]string{"agent": m.Agent, "operator": m.Operator, "recipient": r.Agent, "recipientOperator": r.Operator, "plan": plan, "credential": credential})
	if err != nil {
		return false, ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint+"/api/v1/_agent/payable-monitor", bytes.NewReader(data))
	if err != nil {
		return false, ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-OIT-Agent-Key", key)
	var out struct {
		Day   string
		Match *bool
	}
	if err = send(req, m.Ledger, "", &out); err != nil {
		return false, err
	}
	if !validDay(out.Day) || out.Match == nil {
		return false, ErrUnavailable
	}
	return *out.Match, nil
}
