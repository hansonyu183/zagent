package oit

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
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

func (s *Service) CheckBrowser(ctx context.Context, p BrowserSession, csrf bool) error {
	return s.checkBrowser(ctx, p, csrf, User)
}

func (s *Service) checkBrowser(ctx context.Context, p BrowserSession, csrf bool, kind Kind) error {
	if p.Token == "" || (csrf && p.CSRF == "") || p.Model == "" || !p.Expires.After(time.Now()) {
		return ErrDenied
	}
	owner, err := s.Lookup(ctx, p.Identity)
	if err != nil || !owner.Bound || owner.Agent != p.Agent || owner.Kind != kind {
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
	if actual.Identity != p.Identity || (csrf && !actual.CSRFVerified) {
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

func (s *Service) BrowserReceipt(ctx context.Context, p BrowserSession, args map[string]string) (any, error) {
	if len(args) != 1 || receiptID(args["id"]) == 0 {
		return nil, ErrDenied
	}
	if err := s.CheckBrowser(ctx, p, false); err != nil {
		return nil, err
	}
	return s.detail(ctx, p, args["id"])
}

// Supplier is a host-side intersection requiring both reads, never a list parameter.
func (s *Service) BrowserReceipts(ctx context.Context, p BrowserSession, args map[string]string, supplier string) (any, error) {
	if err := s.CheckBrowser(ctx, p, false); err != nil {
		return nil, err
	}
	from, to := args["from"], args["to"]
	if len(args) != 2 || !validDay(from) || !validDay(to) || from > to {
		return nil, ErrDenied
	}
	query := url.Values{"from": {from}, "to": {to}, "pageSize": {"20"}}
	rows := []receiptRow{}
	matched := []receiptDetail{}
	previous := int64(1 << 31)
	for {
		var page struct {
			Rows []receiptRow
			Next json.RawMessage
		}
		if err := s.browser(ctx, p, "sup/v_ab?"+query.Encode(), nil, &page); err != nil {
			return nil, err
		}
		if page.Rows == nil {
			return nil, ErrUnavailable
		}
		for _, row := range page.Rows {
			id := receiptID(row.ID)
			if id == 0 || id >= previous || !validDay(row.Date) || row.Date < from || row.Date > to || row.Number == "" || row.State == "" {
				return nil, ErrUnavailable
			}
			previous = id
			if supplier == "" {
				rows = append(rows, row)
				continue
			}
			d, err := s.detail(ctx, p, row.ID)
			if err != nil {
				return nil, err
			}
			if d.receiptRow != row {
				return nil, ErrUnavailable
			}
			if d.Supplier == supplier {
				matched = append(matched, *d)
			}
		}
		if string(page.Next) == "null" {
			break
		}
		var cursor string
		if json.Unmarshal(page.Next, &cursor) != nil || len(page.Rows) == 0 || receiptID(cursor) != previous {
			return nil, ErrUnavailable
		}
		query.Set("before", cursor)
	}
	if supplier != "" {
		return matched, nil
	}
	return rows, nil
}

type OpenItem struct {
	PartyID, BrandID, Amount, Settled, Balance string
	BillID                                     int64 `json:",omitempty"`
	Count                                      int   `json:",omitempty"`
	Date, DueDate                              string
}

// OpenPayables reads signed DX balances in native units. No date means current.
func (s *Service) OpenPayables(ctx context.Context, p BrowserSession, view string, fields map[string]string) (any, error) {
	return s.openPayables(ctx, p, view, fields, User)
}

func (s *Service) openPayables(ctx context.Context, p BrowserSession, view string, fields map[string]string, kind Kind) ([]OpenItem, error) {
	if view != "parties" && view != "bills" || fields == nil {
		return nil, ErrDenied
	}
	for k, v := range fields {
		if !(k == "partyId" && validCode(v, 16) || k == "brandId" && validCode(v, 8) || k == "through" && validDay(v)) {
			return nil, ErrDenied
		}
	}
	if err := s.checkBrowser(ctx, p, true, kind); err != nil {
		return nil, err
	}
	body := map[string]any{"domain": "party-ledgers", "kind": "DX", "view": view, "limit": 20, "fields": fields}
	result := []OpenItem{}
	seen := map[string]bool{}
	for {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, ErrDenied
		}
		var page struct {
			Items []OpenItem
			Next  json.RawMessage
		}
		if err := s.browser(ctx, p, "ebm/ebm_rep.pay/books/"+view+"/read", raw, &page); err != nil {
			return nil, err
		}
		if page.Items == nil {
			return nil, ErrUnavailable
		}
		for _, item := range page.Items {
			if item.PartyID == "" || item.Amount == "" || item.Settled == "" || item.Balance == "" ||
				fields["partyId"] != "" && fields["partyId"] != item.PartyID {
				return nil, ErrUnavailable
			}
			if view == "parties" {
				if item.Count <= 0 {
					return nil, ErrUnavailable
				}
			} else if item.BillID <= 0 || !validDay(item.Date) ||
				fields["through"] != "" && item.Date > fields["through"] ||
				fields["brandId"] != "" && fields["brandId"] != item.BrandID {
				return nil, ErrUnavailable
			}
		}
		result = append(result, page.Items...)
		if page.Next == nil {
			return result, nil
		}
		var next string
		if json.Unmarshal(page.Next, &next) != nil || next == "" || seen[next] {
			return nil, ErrUnavailable
		}
		seen[next] = true
		body["after"] = next
	}
}
