//go:build oit_wait

package oit

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
)

type AAPosting struct {
	Revision string
	Receipt  json.RawMessage
}

func (s *Service) AAPosting(ctx context.Context, p BrowserSession, id int32) (AAPosting, error) {
	var post AAPosting
	err := s.get(ctx, p.Ledger, p.Token, "sup/v_ab/"+strconv.Itoa(int(id))+"/posting", &post)
	if err != nil || len(post.Revision) != 64 || len(post.Receipt) == 0 || post.Receipt[0] != '{' {
		return AAPosting{}, ErrUnavailable
	}
	return post, nil
}

// Cross-check the original AA locator and AB number against the current posting.
// Never release either representation as a result of the write.
func (s *Service) MatchAAPosting(ctx context.Context, p BrowserSession, q AACheck) bool {
	var raw json.RawMessage
	var row struct {
		ID            int32
		Number, State string
		Lines         []struct{ SourceVoucherID, SourceItemID int32 }
	}
	if s.get(ctx, p.Ledger, p.Token, "sup/v_ab/by-number/"+url.PathEscape(q.Number), &raw) != nil || json.Unmarshal(raw, &row) != nil || row.Number != q.Number || row.ID <= 0 || q.ID != 0 && row.ID != q.ID || len(row.Lines) != 1 || row.Lines[0].SourceVoucherID != q.SourceID || row.Lines[0].SourceItemID != q.SourceItemID {
		return false
	}
	state := "A"
	switch q.Action {
	case "send":
		state = "F"
	case "approve":
		state = "B"
	}
	if row.State != state {
		return false
	}
	post, err := s.AAPosting(ctx, p, row.ID)
	return err == nil && post.Revision != q.Baseline && bytes.Equal(post.Receipt, raw)
}

// SubmitAA is only for the trusted host after committed one-shot consumption.
// A successful HTTP response alone is never a posting result.
func (s *Service) SubmitAA(ctx context.Context, p BrowserSession, q AACheck) error {
	method, path := http.MethodPost, "/api/v1/sup/v_ab"
	body := map[string]any{"baseline": q.Baseline}
	switch q.Action {
	case "create-from-aa":
		body = map[string]any{"number": q.Number, "date": q.Date, "sourceNumber": q.SourceNumber, "sourceItemId": q.SourceItemID, "quantity": q.Quantity}
	case "edit":
		method = http.MethodPut
		path += "/" + strconv.Itoa(int(q.ID))
		body["quantity"] = q.Quantity
	case "send", "withdraw", "approve", "unapprove":
		path += "/" + strconv.Itoa(int(q.ID)) + "/" + q.Action
	default:
		return ErrDenied
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return ErrDenied
	}
	req, err := http.NewRequestWithContext(ctx, method, s.endpoint+path, bytes.NewReader(raw))
	if err != nil {
		return ErrUnavailable
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", p.CSRF)
	var ignored json.RawMessage
	return send(req, p.Ledger, p.Token, &ignored)
}
