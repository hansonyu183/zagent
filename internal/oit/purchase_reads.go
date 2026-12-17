package oit

import (
	"context"
	"fmt"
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

func (s *Service) PurchaseRead(ctx context.Context, p BrowserSession, tool string, args map[string]string) (any, error) {
	if err := s.CheckBrowser(ctx, p, true); err != nil {
		return nil, err
	}
	read := func(path string, data any) error { return s.get(ctx, p.Ledger, p.Token, "sup/v_ab/"+path, data) }
	switch tool {
	case "sup.v_ab.definition":
		if len(args) != 0 {
			return nil, ErrDenied
		}
		var d receiptDefinition
		if err := read("definition", &d); err != nil {
			return nil, err
		}
		if d.Type != "AB" {
			return nil, ErrUnavailable
		}
		return d, nil
	case "sup.v_ab.numbering":
		if len(args) != 1 || !validDay(args["date"]) {
			return nil, ErrDenied
		}
		var preview numberPreview
		if err := read("numbering/"+args["date"], &preview); err != nil {
			return nil, err
		}
		if preview.Number == "" {
			return nil, ErrUnavailable
		}
		return preview, nil
	case "sup.v_ab.source":
		number, item := args["number"], args["item"]
		itemID := receiptID(item)
		if len(args) != 2 || !ValidVoucherNumber(number, 20) || itemID == 0 {
			return nil, ErrDenied
		}
		var line sourceLine
		if err := read("sources/"+url.PathEscape(number)+"/"+item, &line); err != nil {
			return nil, err
		}
		if line.Number != number || line.ItemID != itemID || line.VoucherID < 1 {
			return nil, ErrUnavailable
		}
		return line, nil
	case "sup.v_ab.sources":
		if len(args) != 0 {
			return nil, ErrDenied
		}
		lines := []sourceLine{}
		type cursor struct{ VoucherID, ItemID int64 }
		var after cursor
		for {
			path := "sources?limit=100"
			if after.VoucherID > 0 {
				path += fmt.Sprintf("&afterVoucherId=%d&afterItemId=%d", after.VoucherID, after.ItemID)
			}
			var page struct {
				Items []sourceLine
				Next  *cursor
			}
			if err := read(path, &page); err != nil {
				return nil, err
			}
			if page.Items == nil {
				return nil, ErrUnavailable
			}
			lines = append(lines, page.Items...)
			if page.Next == nil {
				return lines, nil
			}
			n := *page.Next
			if n.ItemID < 1 || n.VoucherID < 1 || n.VoucherID < after.VoucherID || n.VoucherID == after.VoucherID && n.ItemID <= after.ItemID {
				return nil, ErrUnavailable
			}
			after = n
		}
	default:
		return nil, ErrDenied
	}
}

// AASource binds the visible line to the exact original voucher, including
// when an AA number has been reused.
func (s *Service) AASource(ctx context.Context, p BrowserSession, q AACheck) (any, error) {
	line, err := s.PurchaseRead(ctx, p, "sup.v_ab.source", map[string]string{"number": q.SourceNumber, "item": strconv.Itoa(int(q.SourceItemID))})
	row, ok := line.(sourceLine)
	if err != nil || !ok || row.VoucherID != int64(q.SourceID) {
		return nil, ErrDenied
	}
	if q.Action != "create-from-aa" {
		return row, nil
	}
	def, err := s.PurchaseRead(ctx, p, "sup.v_ab.definition", nil)
	d, ok := def.(receiptDefinition)
	if err != nil || !ok || !d.Material || !d.Enabled {
		return nil, ErrDenied
	}
	preview, err := s.PurchaseRead(ctx, p, "sup.v_ab.numbering", map[string]string{"date": q.Date})
	n, ok := preview.(numberPreview)
	if err != nil || !ok || n.Number != q.Number {
		return nil, ErrDenied
	}
	return []any{row, d, n}, nil
}
