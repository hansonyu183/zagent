package oit

import (
	"context"
	"net/url"
	"strconv"
)

type Filter struct {
	PartyID, BrandID, Through string
	AfterID                   int64
	Limit                     int
}

func (f Filter) Valid() bool {
	return (f.PartyID == "" || validCode(f.PartyID, 16)) && (f.BrandID == "" || validCode(f.BrandID, 8)) && (f.Through == "" || validDay(f.Through)) && f.AfterID >= 0 && f.AfterID <= 2147483647 && f.Limit >= 0 && f.Limit <= 100
}

type Page struct {
	Items []struct {
		PartyID, BrandID, Amount, Settled, Balance, Date, DueDate string
		BillID                                                    int64
	} `json:"items"`
	Next *struct {
		ID int64 `json:"id"`
	} `json:"next,omitempty"`
}

func (s *Service) OpenPage(ctx context.Context, agent, ledger string, f *Filter) (*Page, error) {
	id, token, err := s.access(ctx, Request{Agent: agent}, ledger, "payable-open")
	if err != nil || f == nil {
		return nil, err
	}
	page, err := s.openPage(ctx, ledger, token, *f)
	if err != nil {
		return nil, err
	}
	if err = s.verify(ctx, id, token); err != nil {
		return nil, err
	}
	if err = s.active(ctx, agent, []string{ledger}); err != nil {
		return nil, err
	}
	return page, nil
}
func (s *Service) openPage(ctx context.Context, ledger, token string, f Filter) (*Page, error) {
	if !f.Valid() {
		return nil, ErrDenied
	}
	q := url.Values{}
	for k, v := range map[string]string{"partyId": f.PartyID, "brandId": f.BrandID, "through": f.Through} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if f.AfterID > 0 {
		q.Set("afterId", strconv.FormatInt(f.AfterID, 10))
	}
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	var page Page
	if err := s.get(ctx, ledger, token, "ebm/ebm_rep.pay/C/open?"+q.Encode(), &page); err != nil {
		return nil, err
	}
	if page.Items == nil || page.Next != nil && page.Next.ID <= f.AfterID {
		return nil, ErrUnavailable
	}
	for _, row := range page.Items {
		if row.BillID <= f.AfterID || row.PartyID == "" || row.Balance == "" {
			return nil, ErrUnavailable
		}
	}
	return &page, nil
}
