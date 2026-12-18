package main

import (
	"context"
	"encoding/json"
	"io"
	"os"

	"github.com/hansonyu183/zagent/internal/abgate"
	"github.com/hansonyu183/zagent/internal/oit"
)

func (h host) payableLogin(ledger, operator string, login browserLogin) oit.BrowserSession {
	d := login.Data
	if login.Code == nil || *login.Code != 0 || login.Model != h.Model || ledger != d.Ledger.ID || operator != d.Operator.ID ||
		d.Routes["report:ds_012"] != "rep_ds/ds_ds_012" || !d.Permissions.Resources["reports:report:ds_012"].Read ||
		d.Application.ReportFacts["ds_012"].Revision == "" {
		return oit.BrowserSession{}
	}
	p := h.browserSession(login)
	p.Revision = d.Application.ReportFacts["ds_012"].Revision
	return p
}

func (h host) payablePolicy(ctx context.Context, p oit.BrowserSession) string {
	if p.Agent == "" || p.Model != h.Model {
		return "denied"
	}
	return h.onlinePolicy(ctx, "rep_ds.ds_012.query")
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
	return reply{State: "ok"}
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
	var stop any
	if err := in.Decode(&stop); err != io.EOF {
		return oit.ErrDenied
	}
	return nil
}
