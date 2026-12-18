package oit

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
)

// AACheck is the original action snapshot held by the trusted host. Before is
// only the saved pre-edit receipt. This boundary never submits an action.
type AACheck struct {
	Phase        string          `json:"phase,omitempty"`
	Action       string          `json:"action"`
	Number       string          `json:"number"`
	SourceNumber string          `json:"sourceNumber"`
	SourceID     int32           `json:"sourceId"`
	SourceItemID int32           `json:"sourceItemId"`
	ID           int32           `json:"id,omitempty"`
	Baseline     string          `json:"baseline,omitempty"`
	Date         string          `json:"date,omitempty"`
	Quantity     string          `json:"quantity,omitempty"`
	Before       json.RawMessage `json:"before,omitempty"`
}

func (s *Service) CheckAA(ctx context.Context, p BrowserSession, q AACheck) error {
	if q.Phase != "permission" && q.Phase != "result" || !ValidVoucherNumber(q.Number, 20) || !ValidVoucherNumber(q.SourceNumber, 20) || q.SourceID <= 0 || q.SourceItemID <= 0 || (len(q.Before) > 0) != (q.Phase == "result" && q.Action == "edit") {
		return ErrDenied
	}
	phase := q.Phase
	q.Phase = ""
	body, err := json.Marshal(q)
	if err != nil || len(body) > 96<<10 {
		return ErrDenied
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint+"/api/v1/sup/v_ab/"+phase+"s", bytes.NewReader(body))
	if err != nil {
		return ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", p.CSRF)
	var response struct{ Verified string }
	if err = send(req, p.Ledger, p.Token, &response); err != nil {
		return err
	}
	if response.Verified != phase {
		return ErrUnavailable
	}
	return nil
}
