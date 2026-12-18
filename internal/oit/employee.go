package oit

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
)

// Employee uses only a configured local server. No tool binding is involved.
type Employee struct{ service Service }
type Login struct{ Token, CSRFToken string }

func NewEmployee(address string) (Employee, error) {
	addr, err := netip.ParseAddrPort(address)
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		return Employee{}, ErrDenied
	}
	return Employee{Service{endpoint: "http://" + addr.String()}}, nil
}

func (c Employee) Login(ctx context.Context, ledger, operator, password string) (Login, Identity, error) {
	raw, _ := json.Marshal(map[string]string{"operator": operator, "password": password})
	req, err := http.NewRequestWithContext(ctx, "POST", c.service.endpoint+"/api/v1/_session/signin", bytes.NewReader(raw))
	if err != nil {
		return Login{}, Identity{}, ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	var s Login
	if err = send(req, ledger, "", &s); err != nil {
		return Login{}, Identity{}, err
	}
	who, err := c.Current(ctx, ledger, s)
	return s, who, err
}

func (c Employee) Current(ctx context.Context, ledger string, s Login) (Identity, error) {
	if s.CSRFToken == "" {
		return Identity{}, ErrDenied
	}
	return c.service.current(ctx, ledger, s)
}

func (svc *Service) current(ctx context.Context, ledger string, s Login) (Identity, error) {
	if ledger == "" || s.Token == "" {
		return Identity{}, ErrDenied
	}
	req, err := http.NewRequestWithContext(ctx, "GET", svc.endpoint+"/api/v1/_session", nil)
	if err != nil {
		return Identity{}, ErrUnavailable
	}
	req.Header.Set("X-CSRF-Token", s.CSRFToken)
	var out struct {
		Identity
		CSRFVerified bool
	}
	if err = send(req, ledger, s.Token, &out); err != nil {
		return Identity{}, err
	}
	if s.CSRFToken != "" && !out.CSRFVerified || out.Ledger != ledger || out.Operator == "" {
		return Identity{}, ErrDenied
	}
	return out.Identity, nil
}

func (c Employee) Receipt(ctx context.Context, p BrowserSession, id, number string) (string, error) {
	if id != "" {
		if receiptID(id) == 0 {
			return "", ErrDenied
		}
		if number == "" {
			d, err := c.service.detail(ctx, p, id)
			if err != nil {
				return "", err
			}
			number = d.Number
		}
	}
	if !ValidVoucherNumber(number, 20) {
		return "", ErrDenied
	}
	var row struct {
		ID     int64
		Number string
	}
	if err := c.service.get(ctx, p.Ledger, p.Token, "sup/v_ab/by-number/"+url.PathEscape(number), &row); err != nil {
		return "", err
	}
	if row.Number != number || id != "" && strconv.FormatInt(row.ID, 10) != id {
		return "", ErrDenied
	}
	return number, nil
}

func (c Employee) Payable(ctx context.Context, p BrowserSession) error {
	var init struct{ Revision string }
	if err := c.service.browser(ctx, p, "rep_ds/ds_ds_012/initialize", nil, &init); err != nil {
		return err
	}
	if init.Revision == "" {
		return ErrDenied
	}
	return nil
}
