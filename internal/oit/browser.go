package oit

import (
	"bytes"
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// BrowserSession never enters ordinary tool messages, offline grants or storage.
type BrowserSession struct {
	Binding
	Token, CSRF, Model, Revision string `json:"-"`
	Expires                      time.Time
}

func (s *Service) browser(ctx context.Context, p BrowserSession, path string, body []byte, data any) error {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, s.endpoint+"/api/v1/"+path, bytes.NewReader(body))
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

func (s *Service) CheckBrowser(ctx context.Context, p BrowserSession) error {
	if p.Token == "" || p.CSRF == "" || p.Model == "" || !p.Expires.After(time.Now()) {
		return ErrDenied
	}
	owner, err := s.Lookup(ctx, p.Identity)
	if err != nil || !owner.Bound || owner.Agent != p.Agent || owner.Kind != User {
		return ErrDenied
	}
	actual, err := s.current(ctx, p.Ledger, Login{Token: p.Token, CSRFToken: p.CSRF})
	if err != nil {
		return err
	}
	if actual != p.Identity {
		return ErrDenied
	}
	return s.active(ctx, p.Agent, []string{p.Ledger})
}

type receiptRow struct{ ID, Number, Date, State string }
type receiptDetail struct {
	receiptRow
	Supplier string
	Items    []map[string]*string
}

func validDay(v string) bool { d, e := time.Parse("20060102", v); return e == nil && d.Year() > 0 }
func validCode(v string, n int) bool {
	return v != "" && utf8.RuneCountInString(v) <= n && strings.TrimSpace(v) == v && strings.IndexFunc(v, unicode.IsControl) < 0
}
func receiptID(v string) int64 {
	id, err := strconv.ParseInt(v, 10, 32)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != v {
		return 0
	}
	return id
}

func (s *Service) detail(ctx context.Context, p BrowserSession, id string) (*receiptDetail, error) {
	var data struct {
		Type, ID string
		Sections []struct {
			Title string
			Rows  []map[string]*string
		}
	}
	if err := s.browser(ctx, p, "sup/v_ab/"+id, nil, &data); err != nil {
		return nil, err
	}
	if data.Type != "AB" || data.ID != id {
		return nil, ErrUnavailable
	}
	sections := map[string][]map[string]*string{}
	for _, sec := range data.Sections {
		if _, ok := sections[sec.Title]; ok {
			return nil, ErrUnavailable
		}
		sections[sec.Title] = sec.Rows
	}
	head, material, items := sections["通用头（原值）"], sections["物资头（金额为存储值）"], sections["物资主子项（数量及金额为存储值）"]
	if len(head) != 1 || len(material) != 1 || items == nil {
		return nil, ErrUnavailable
	}
	field := func(m map[string]*string, k string) string {
		if m[k] == nil {
			return ""
		}
		return *m[k]
	}
	h, m := head[0], material[0]
	row := receiptRow{id, field(h, "voucher_no"), field(h, "voucher_date"), field(h, "state")}
	supplier := field(m, "eba_id")
	if field(h, "voucher_type") != "AB" || field(h, "voucher_id") != id || field(m, "voucher_id") != id || field(m, "eba_type") != "B" || strings.TrimSpace(supplier) == "" || !validDay(row.Date) || row.Number == "" || row.State == "" {
		return nil, ErrUnavailable
	}
	result := &receiptDetail{receiptRow: row, Supplier: supplier, Items: []map[string]*string{}}
	for _, item := range items {
		line := map[string]*string{}
		for _, key := range []string{"item_id", "res_id", "inp_num", "std_num", "tax_amount", "total_amount", "ref_voucher_type", "ref_voucher_id", "ref_voucher_no", "ref_item_id"} {
			v, ok := item[key]
			if !ok {
				return nil, ErrUnavailable
			}
			line[key] = v
		}
		result.Items = append(result.Items, line)
	}
	return result, nil
}
