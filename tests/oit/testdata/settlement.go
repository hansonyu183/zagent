// Test overlay only. No public tool, offline path, or F query.
package oit

import (
	"context"
	"net/url"
	"strconv"
)

type Allocation struct {
	VoucherID, ItemID, BillID               int64
	VoucherNumber, BillNumber, Date, Amount string
}

type AllocationScope struct {
	Party, Brand, From, Through string
	BillID                      int64
}

// Only return matching visible allocations. Missing rows cannot establish non-payment.
func (s *Service) Allocations(ctx context.Context, p BrowserSession, scope AllocationScope) ([]Allocation, error) {
	if !validCode(scope.Party, 16) || !validCode(scope.Brand, 8) || !validDay(scope.From) || !validDay(scope.Through) || scope.From > scope.Through || scope.BillID <= 0 {
		return nil, ErrDenied
	}
	params := url.Values{"partyId": {scope.Party}, "brandId": {scope.Brand}, "from": {scope.From}, "through": {scope.Through}, "limit": {"1"}}
	type cursor struct{ ID, Item int64 }
	var last cursor
	var rows []Allocation
	for {
		var page struct {
			Items []struct {
				Allocation
				Kind, PartyID, BrandID, Action, VoucherType string
			}
			Next *cursor
		}
		if err := s.get(ctx, p.Ledger, p.Token, "ebm/ebm_rep.pay/C/flows?"+params.Encode(), &page); err != nil {
			return nil, err
		}
		for _, r := range page.Items {
			if r.Kind != "C" || r.PartyID != scope.Party || r.BrandID != scope.Brand || !validDay(r.Date) || r.Date < scope.From || r.Date > scope.Through {
				return nil, ErrUnavailable
			}
			if r.Action == "B" && r.VoucherType == "DB" && r.BillID == scope.BillID {
				if r.VoucherID <= 0 || r.ItemID <= 0 || r.VoucherNumber == "" || r.BillNumber == "" || r.Amount == "" {
					return nil, ErrUnavailable
				}
				rows = append(rows, r.Allocation)
			}
		}
		if page.Next == nil {
			break
		}
		n := *page.Next
		if n.ID <= 0 || n.Item <= 0 || n.ID < last.ID || n.ID == last.ID && n.Item <= last.Item {
			return nil, ErrUnavailable
		}
		last = n
		params.Set("afterId", strconv.FormatInt(n.ID, 10))
		params.Set("afterItem", strconv.FormatInt(n.Item, 10))
	}
	if len(rows) == 0 {
		return nil, ErrUnavailable
	}
	return rows, nil
}
