package oit

import (
	"context"
	"math/big"
	"strconv"
	"time"
)

// Proof is supplied by the trusted host. identity-ab-v1 cannot read payables.
type Proof struct {
	Binding
	Token string `json:"-"`
}

type Payable struct {
	BillID           int64
	DueDate, Balance string
}

// PayableDetails selects the current open C bills visible to both parties.
// The caller supplies the ledger business date, not the scheduled batch timestamp.
// This check does not authorize a channel or send a message.
func (s *Service) PayableDetails(ctx context.Context, monitor, recipient Proof, day string) ([]Payable, error) {
	if _, err := time.Parse("20060102", day); err != nil || monitor.Ledger != recipient.Ledger {
		return nil, ErrDenied
	}
	visible := make(map[Payable]bool)
	err := s.overdue(ctx, monitor, Dedicated, day, func(b Payable) { visible[b] = true })
	if err != nil {
		return nil, err
	}
	var rows []Payable
	err = s.overdue(ctx, recipient, User, day, func(b Payable) {
		if visible[b] {
			rows = append(rows, b)
		}
	})
	if err != nil {
		return nil, err
	}
	for _, p := range []Proof{monitor, recipient} {
		if err := s.active(ctx, p.Agent, []string{p.Ledger}); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

func (s *Service) overdue(ctx context.Context, p Proof, k Kind, day string, visit func(Payable)) error {
	owner, err := s.Lookup(ctx, p.Identity)
	if err != nil || !owner.Bound || owner.Agent != p.Agent || owner.Kind != k {
		return ErrDenied
	}
	if err = s.verify(ctx, p.Identity, p.Token); err != nil {
		return err
	}
	const path = "ebm/ebm_rep.pay/C/open"
	var cursor int64
	for {
		query := path
		if cursor > 0 {
			query += "?afterId=" + strconv.FormatInt(cursor, 10)
		}
		var page struct {
			Items []struct {
				Payable
				Kind string
			}
			Next *struct{ ID int64 }
		}
		if err = s.get(ctx, p.Ledger, p.Token, query, &page); err != nil {
			return err
		}
		if page.Items == nil {
			return ErrUnavailable
		}
		for _, row := range page.Items {
			if row.Kind != "C" || row.BillID <= cursor {
				return ErrUnavailable
			}
			due, err := row.overdue(day)
			if err != nil {
				return err
			}
			if due {
				visit(row.Payable)
			}
		}
		if page.Next == nil {
			return nil
		}
		if page.Next.ID <= cursor {
			return ErrUnavailable
		}
		cursor = page.Next.ID
	}
}

func (b Payable) overdue(day string) (bool, error) {
	if b.DueDate == "" {
		return false, nil
	}
	if _, err := time.Parse("20060102", b.DueDate); err != nil {
		return false, ErrUnavailable
	}
	amount, ok := new(big.Rat).SetString(b.Balance)
	if !ok {
		return false, ErrUnavailable
	}
	return b.DueDate < day && amount.Sign() > 0, nil
}
