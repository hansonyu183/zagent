package oit

import (
	"context"
	"strconv"
	"time"
)

// PayableMatch is called inside the trusted host's lease and pair checks.
func (s *Service) PayableMatch(ctx context.Context, m, r Binding, day string) (bool, error) {
	i, ok := s.grants.(*issuer)
	if !ok || !validDay(day) || m.Ledger == "" || m.Ledger != r.Ledger || m.Agent == r.Agent || m.Operator == r.Operator {
		return false, ErrDenied
	}
	var tokens [2]string
	var items [2][]OpenItem
	pair := [2]Binding{m, r}
	for n, b := range pair {
		var sealed []byte
		if err := s.db.QueryRow(ctx, "SELECT sealed FROM oit_bindings WHERE agent=$1 AND ledger=$2 AND operator=$3 AND state='active'", b.Agent, b.Ledger, b.Operator).Scan(&sealed); err != nil {
			return false, ErrDenied
		}
		grant, err := s.open(b, sealed)
		if err != nil {
			return false, err
		}
		var out struct {
			Scope, Token string
			ExpiresAt    time.Time
		}
		if i.post(ctx, b, "exchange", string(grant), "", "", "payable-open", &out) != nil || out.Scope != "payable-open" || !out.ExpiresAt.After(time.Now()) {
			return false, ErrOffline
		}
		tokens[n] = out.Token
		if err = s.verify(ctx, b.Identity, out.Token); err != nil {
			return false, err
		}
		items[n], err = s.openBills(ctx, b.Ledger, out.Token)
		if err != nil {
			return false, err
		}
	}
	for n, b := range pair {
		if err := s.verify(ctx, b.Identity, tokens[n]); err != nil {
			return false, err
		}
	}
	return overlap(items[0], items[1], day)
}

func (s *Service) openBills(ctx context.Context, ledger, token string) ([]OpenItem, error) {
	var all []OpenItem
	var after int64
	for {
		path := "ebm/ebm_rep.pay/C/open?limit=100"
		if after > 0 {
			path += "&afterId=" + strconv.FormatInt(after, 10)
		}
		var page struct {
			Items []OpenItem
			Next  *struct{ ID int64 }
		}
		if err := s.get(ctx, ledger, token, path, &page); err != nil {
			return nil, err
		}
		if page.Items == nil {
			return nil, ErrUnavailable
		}
		for _, item := range page.Items {
			if item.BillID <= 0 || item.PartyID == "" || item.Balance == "" {
				return nil, ErrUnavailable
			}
		}
		all = append(all, page.Items...)
		if page.Next == nil {
			return all, nil
		}
		if page.Next.ID <= after {
			return nil, ErrUnavailable
		}
		after = page.Next.ID
	}
}
