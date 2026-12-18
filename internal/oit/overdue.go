package oit

import (
	"context"
	"math/big"
)

// OnlineOverdue reveals only whether the two current DX scopes overlap on
// an overdue bill. A dedicated login cannot use the ordinary browser tools.
func (s *Service) OnlineOverdue(ctx context.Context, monitor, recipient BrowserSession, day string) (bool, error) {
	if !validDay(day) || monitor.Agent == recipient.Agent || monitor.Ledger != recipient.Ledger || monitor.Operator == recipient.Operator {
		return false, ErrDenied
	}
	bills, err := s.openPayables(ctx, monitor, "bills", map[string]string{}, Dedicated)
	if err != nil {
		return false, err
	}
	visible, err := s.openPayables(ctx, recipient, "bills", map[string]string{}, User)
	if err != nil {
		return false, err
	}
	matched, err := overlap(bills, visible, day)
	if err != nil || !matched {
		return false, err
	}
	if err = s.checkBrowser(ctx, monitor, true, Dedicated); err != nil {
		return false, err
	}
	if err = s.CheckBrowser(ctx, recipient, true); err != nil {
		return false, err
	}
	return true, nil
}
func overlap(bills, visible []OpenItem, day string) (bool, error) {
	due := map[int64]OpenItem{}
	for _, b := range bills {
		if b.DueDate == "" {
			continue
		}
		balance, ok := new(big.Rat).SetString(b.Balance)
		if !ok || !validDay(b.DueDate) {
			return false, ErrUnavailable
		}
		if b.DueDate < day && balance.Sign() > 0 {
			due[b.BillID] = b
		}
	}
	for _, b := range visible {
		if due[b.BillID] == b {
			return true, nil
		}
	}
	return false, nil
}
