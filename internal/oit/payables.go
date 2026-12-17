package oit

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// PayableSession never enters ordinary tool messages, offline grants or storage.
type PayableSession struct {
	Binding
	Token, CSRF, Model, Revision string `json:"-"`
	Expires                      time.Time
}

type PayableFilters struct {
	Supplier   string `json:"supplier"`
	DueThrough string `json:"due_through"`
}

type PayableResult struct {
	Rows   []map[string]string `json:"rows"`
	Totals map[string]string   `json:"totals"`
}

type payablePage struct {
	PayableResult
	QueryID        string
	Page, PageSize int
	RowCount       *int
	ExpiresAt      time.Time
}

func (s *Service) report(ctx context.Context, p PayableSession, path string, body []byte, data any) error {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, s.endpoint+"/api/v1/rep_ds/ds_ds_012/"+path, bytes.NewReader(body))
	if err != nil {
		return ErrUnavailable
	}
	req.Header.Set("X-OIT-Model-Version", p.Model)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", p.CSRF)
	}
	envelope := struct {
		Code *int
		Data any
	}{Data: data}
	if err := exchangeJSON(req, p.Ledger, p.Token, &envelope); err != nil {
		return err
	}
	if envelope.Code == nil || *envelope.Code != 0 {
		return ErrUnavailable
	}
	return nil
}

// InitializePayables never returns default parameters or authorizes an export.
func (s *Service) InitializePayables(ctx context.Context, p PayableSession) error {
	if p.Token == "" || p.CSRF == "" || p.Model == "" || p.Revision == "" || !p.Expires.After(time.Now()) {
		return ErrDenied
	}
	owner, err := s.Lookup(ctx, p.Identity)
	if err != nil || !owner.Bound || owner.Agent != p.Agent || owner.Kind != User {
		return ErrDenied
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoint+"/api/v1/_session", nil)
	if err != nil {
		return ErrUnavailable
	}
	req.Header.Set("X-CSRF-Token", p.CSRF)
	var actual struct {
		Identity
		CSRFVerified bool
	}
	if err := send(req, p.Ledger, p.Token, &actual); err != nil {
		return err
	}
	if actual.Identity != p.Identity || !actual.CSRFVerified {
		return ErrDenied
	}
	var init struct{ Revision string }
	if err := s.report(ctx, p, "initialize", nil, &init); err != nil {
		return err
	}
	if init.Revision != p.Revision {
		return ErrDenied
	}
	return s.active(ctx, p.Agent, []string{p.Ledger})
}

func (f PayableFilters) Valid() bool {
	day, err := time.Parse(time.DateOnly, f.DueThrough)
	return err == nil && time.Date(day.Year(), day.Month()-3, 1, 0, 0, 0, 0, time.UTC).Year() > 0 && f.Supplier != "" &&
		utf8.ValidString(f.Supplier) && utf8.RuneCountInString(f.Supplier) <= 16 && strings.TrimSpace(f.Supplier) == f.Supplier && strings.IndexFunc(f.Supplier, unicode.IsControl) < 0
}

// QueryPayables follows only the query ID returned by this call. No partial
// output is released if any page is missing, expires or fails scope checks.
func (s *Service) QueryPayables(ctx context.Context, p PayableSession, f PayableFilters) (*PayableResult, error) {
	if !f.Valid() {
		return nil, ErrDenied
	}
	if err := s.InitializePayables(ctx, p); err != nil {
		return nil, err
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, ErrUnavailable
	}
	checked := func(v string) any { return map[string]any{"checked": true, "value": v} }
	body, err := json.Marshal(map[string]any{"revision": p.Revision, "executionId": hex.EncodeToString(id[:]),
		"parameters": map[string]any{"supplier": checked(f.Supplier), "due_through": checked(f.DueThrough)}})
	if err != nil {
		return nil, ErrUnavailable
	}
	path := "query"
	cutoff := strings.ReplaceAll(f.DueThrough, "-", "")
	result := PayableResult{Rows: []map[string]string{}}
	var query string
	var count int
	for page := 1; ; page++ {
		var current payablePage
		if err := s.report(ctx, p, path, body, &current); err != nil {
			return nil, err
		}
		if current.Page != page || current.PageSize != 100 || current.QueryID == "" || current.RowCount == nil || !current.ExpiresAt.After(time.Now()) || current.Rows == nil {
			return nil, ErrUnavailable
		}
		if page == 1 {
			query, count = current.QueryID, *current.RowCount
			result.Totals = current.Totals
			if count < 0 || count > 5000 || result.Totals["balance"] == "" || result.Totals["amount"] == "" || result.Totals["settled"] == "" {
				return nil, ErrUnavailable
			}
		} else if current.QueryID != query || *current.RowCount != count || !maps.Equal(current.Totals, result.Totals) {
			return nil, ErrUnavailable
		}
		if len(current.Rows) != min(100, count-len(result.Rows)) {
			return nil, ErrUnavailable
		}
		for _, row := range current.Rows {
			if _, err := time.Parse("20060102", row["dueDate"]); err != nil || row["supplierId"] != f.Supplier || row["billId"] == "" || row["dueDate"] > cutoff {
				return nil, ErrDenied
			}
		}
		result.Rows = append(result.Rows, current.Rows...)
		if len(result.Rows) == count {
			break
		}
		path = "results?queryId=" + url.QueryEscape(query) + "&page=" + strconv.Itoa(page+1)
		body = nil
	}
	if err := s.active(ctx, p.Agent, []string{p.Ledger}); err != nil {
		return nil, err
	}
	return &result, nil
}
