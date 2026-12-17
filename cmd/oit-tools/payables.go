package main

import (
	"context"
	"encoding/json"
	"io"
	"os"

	"github.com/hansonyu183/zagent/internal/abgate"
	"github.com/hansonyu183/zagent/internal/oit"
)

// Only the trusted receiver may supply Filters, from verified context.filters.
// Arguments are the two proposed tool values, never session or routing options.
type payableScope struct {
	Ledger, Report string
	oit.PayableFilters
}
type payableRequest struct {
	Filters   payableScope
	Arguments oit.PayableFilters
}

func (h host) payableLogin(ledger, operator string, login browserLogin) oit.BrowserSession {
	d := login.Data
	if h.Payables.Tool == "" || login.Code == nil || *login.Code != 0 || login.Model != h.Model || ledger != d.Ledger.ID || operator != d.Operator.ID ||
		d.Routes["report:ds_012"] != h.Payables.Route || !d.Permissions.Resources["reports:report:ds_012"].Read ||
		d.Application.ReportFacts["ds_012"].Revision != h.Payables.Revision {
		return oit.BrowserSession{}
	}
	p := h.browserSession(login)
	p.Revision = h.Payables.Revision
	return p
}

func (h host) payablePolicy(ctx context.Context, p oit.BrowserSession) string {
	if p.Agent == "" || h.Payables.Tool == "" || p.Model != h.Model || p.Revision != h.Payables.Revision {
		return "denied"
	}
	return h.onlinePolicy(ctx, h.Payables.Tool)
}

func (h host) onlinePolicy(ctx context.Context, tool string) string {
	if h.db.QueryRow(ctx, `SELECT 1 FROM gov_agents WHERE id=$1 AND owner_id IS NULL`, h.agent).Scan(nil) != nil {
		return "denied"
	}
	return h.policyFor(ctx, "operation:oit:"+tool)
}

func (h host) payableCatalog(ctx context.Context, p oit.BrowserSession) reply {
	if state := h.payablePolicy(ctx, p); state != "allow" {
		return reply{State: state}
	}
	if err := h.service.InitializePayables(ctx, p); err != nil {
		return failure(err)
	}
	return reply{State: "ok", Tools: []string{h.Payables.Tool}}
}

func (h host) queryPayables(ctx context.Context, p oit.BrowserSession, q payableRequest) reply {
	if q.Filters.Ledger != p.Ledger || q.Filters.Report != "ds_012" || q.Filters.PayableFilters != q.Arguments {
		return reply{State: "invalid"}
	}
	if state := h.payablePolicy(ctx, p); state != "allow" {
		return reply{State: state}
	}
	result, err := h.service.QueryPayables(ctx, p, q.Arguments)
	if err != nil {
		return failure(err)
	}
	return h.releaseRead(ctx, p, h.Version, true, func() string { return h.payablePolicy(ctx, p) }, result)
}

func (h host) servePayables(ctx context.Context, ledger, operator string, in *json.Decoder, out *json.Encoder) error {
	var login browserLogin
	if err := in.Decode(&login); err != nil {
		return err
	}
	if h.sync(ctx) != nil {
		return out.Encode(reply{State: "unavailable"})
	}
	p := h.payableLogin(ledger, operator, login)
	initial := h.payableCatalog(ctx, p)
	if initial.State != "ok" {
		return out.Encode(initial)
	}
	l, err := abgate.Listen(os.Getenv(oit.PayablesSocket))
	if err != nil {
		return err
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go serveChecks(ctx, l, func(ctx context.Context, b oit.Binding) bool {
		current := h
		return b == p.Binding && current.sync(ctx) == nil && current.payableCatalog(ctx, p).State == "ok"
	})
	if err := out.Encode(initial); err != nil {
		return err
	}
	in.DisallowUnknownFields()
	for {
		var q payableRequest
		if err := in.Decode(&q); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		current := h
		if current.sync(ctx) != nil || current.Version != h.Version {
			return out.Encode(reply{State: "unavailable"})
		}
		if err := out.Encode(current.queryPayables(ctx, p, q)); err != nil {
			return err
		}
	}
}
