package main

import (
	"context"
	"time"

	"github.com/hansonyu183/zagent/internal/oit"
)

// Private host input only. The authenticated adapter adds the response's
// X-OIT-Model-Version to the successful browser sign-in envelope.
type browserLogin struct {
	Model string
	Code  *int
	Data  struct {
		Ledger, Operator  struct{ ID string }
		Token, CSRFToken  string
		AbsoluteExpiresAt time.Time
		Routes            map[string]string
		Application       struct {
			ReportFacts map[string]struct{ Revision string }
		}
		Permissions struct {
			Resources map[string]struct {
				Read bool
			}
		}
	}
}

func (h *host) browserSession(login browserLogin) oit.BrowserSession {
	d := login.Data
	return oit.BrowserSession{Binding: oit.Binding{Agent: h.agent, Identity: oit.Identity{Ledger: d.Ledger.ID, Operator: d.Operator.ID}}, Token: d.Token, CSRF: d.CSRFToken, Model: login.Model, Expires: d.AbsoluteExpiresAt}
}

func (h *host) session(ctx context.Context, ledger, operator string, login browserLogin) (oit.BrowserSession, error) {
	d := login.Data
	if login.Model != h.Model {
		return oit.BrowserSession{}, oit.ErrUnavailable
	}
	if login.Code == nil || *login.Code != 0 || ledger != d.Ledger.ID || operator == "" || operator != d.Operator.ID {
		return oit.BrowserSession{}, oit.ErrDenied
	}
	p := h.browserSession(login)
	return p, h.service.CheckBrowser(ctx, p)
}
