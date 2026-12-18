package oit

import (
	"context"
	"net/url"
	"strconv"
)

func ValidVoucherNumber(number string, limit int) bool {
	return validCode(number, limit) && number != "." && number != ".."
}

// Native reads use the same verified online identity, never a grant exchange.
type sourceLine struct {
	VoucherID          int64   `json:"voucherId"`
	ItemID             int64   `json:"itemId"`
	Number             string  `json:"number"`
	Date               string  `json:"date"`
	Supplier           *string `json:"supplier"`
	Product            *string `json:"product"`
	InputUnit          *string `json:"inputUnit"`
	StandardUnit       *string `json:"standardUnit"`
	RemainingInput     string  `json:"remainingInput"`
	RemainingStandard  string  `json:"remainingStandard"`
	RemainingAuxiliary string  `json:"remainingAuxiliary"`
}
type numberPreview struct {
	Number string `json:"number"`
}
type receiptDefinition struct {
	Type      string  `json:"type"`
	Name      *string `json:"name"`
	Material  bool    `json:"material"`
	Enabled   bool    `json:"enabled"`
	CheckMode *string `json:"checkMode"`
	Numbering struct {
		Prefix    *string `json:"prefix"`
		DateMask  *string `json:"dateMask"`
		Width     *int    `json:"width"`
		Separator *string `json:"separator"`
	} `json:"numbering"`
}

// AASource verifies the employee's exact original before confirmation.
func (s *Service) AASource(ctx context.Context, p BrowserSession, q AACheck) (any, error) {
	if !ValidVoucherNumber(q.SourceNumber, 20) || q.SourceItemID <= 0 || q.SourceID <= 0 {
		return nil, ErrDenied
	}
	if err := s.CheckBrowser(ctx, p); err != nil {
		return nil, err
	}
	read := func(path string, data any) error { return s.get(ctx, p.Ledger, p.Token, "sup/v_ab/"+path, data) }
	var row sourceLine
	if read("sources/"+url.PathEscape(q.SourceNumber)+"/"+strconv.FormatInt(int64(q.SourceItemID), 10), &row) != nil || row.Number != q.SourceNumber || row.ItemID != int64(q.SourceItemID) || row.VoucherID != int64(q.SourceID) {
		return nil, ErrDenied
	}
	if q.Action != "create-from-aa" {
		return row, nil
	}
	var d receiptDefinition
	var n numberPreview
	if !validDay(q.Date) || q.Number == "" || read("definition", &d) != nil || d.Type != "AB" || !d.Material || !d.Enabled || read("numbering/"+q.Date, &n) != nil || n.Number != q.Number {
		return nil, ErrDenied
	}
	return []any{row, d, n}, nil
}
