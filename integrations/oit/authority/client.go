// Package authority binds employee operations to a live OIT login.
package authority

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/hansonyu183/zagent/internal/oit"
)

type Actor = oit.Identity

var (
	ErrForbidden    = oit.ErrDenied
	ErrInvalidInput = errors.New("invalid input")
	ErrUnavailable  = oit.ErrUnavailable
	ErrConflict     = errors.New("conflict")
)

type Client struct{ oit.Employee }

func New(addr string) (Client, error) {
	e, err := oit.NewEmployee(addr)
	return Client{e}, err
}

func (c Client) OnlineActor(r *http.Request) (Actor, error) {
	if r.Method != "POST" {
		return Actor{}, ErrInvalidInput
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return Actor{}, ErrForbidden
	}
	return c.Current(r.Context(), r.Header.Get("X-OIT-Ledger"), oit.Login{Token: token, CSRFToken: r.Header.Get("X-CSRF-Token")})
}

type sessionKey struct{}

func WithSession(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), sessionKey{}, r))
}

func (c Client) session(ctx context.Context, a Actor) (oit.BrowserSession, error) {
	r, ok := ctx.Value(sessionKey{}).(*http.Request)
	if !ok {
		return oit.BrowserSession{}, ErrForbidden
	}
	who, err := c.OnlineActor(r.WithContext(ctx))
	if err != nil {
		return oit.BrowserSession{}, err
	}
	if who != a {
		return oit.BrowserSession{}, ErrForbidden
	}
	return oit.BrowserSession{Binding: oit.Binding{Identity: a}, Token: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), Model: "oit-application-model-29"}, nil
}

func (c Client) RequireActive(ctx context.Context, a Actor) error {
	_, err := c.session(ctx, a)
	return err
}

func (c Client) ReceiptNumber(ctx context.Context, a Actor, id, number string) (string, error) {
	p, err := c.session(ctx, a)
	if err != nil {
		return "", err
	}
	return c.Receipt(ctx, p, id, number)
}

func (c Client) CheckPayable(ctx context.Context, a Actor) error {
	p, err := c.session(ctx, a)
	if err != nil {
		return err
	}
	return c.Payable(ctx, p)
}
