package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"

	"github.com/hansonyu183/zagent/internal/oit"
)

// A private pipe is bound to one trusted sign-in. Re-login replaces the pipe.
func (h *host) serveOnline(ctx context.Context, ledger, operator, module string, in *json.Decoder, out *json.Encoder) error {
	var login browserLogin
	if err := in.Decode(&login); err != nil {
		return err
	}
	if h.sync(ctx) != nil {
		return out.Encode(reply{State: "unavailable"})
	}
	catalog, p := h.browserCatalog(ctx, ledger, operator, module, login, false)
	if err := out.Encode(catalog.reply); err != nil || catalog.State != "ok" {
		return err
	}
	version := h.Version
	in.DisallowUnknownFields()
	for {
		var q onlineQuery
		if err := in.Decode(&q); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if h.sync(ctx) != nil || version != h.Version {
			return out.Encode(reply{State: "unavailable"})
		}
		r := h.onlineCall(ctx, p, version, catalog.Tools, q)
		if err := out.Encode(r); err != nil || r.State != "ok" {
			return err
		}
	}
}

type onlineQuery struct {
	Tool      string
	Arguments map[string]string
	Supplier  *string
}

func (h *host) onlineCall(ctx context.Context, p oit.BrowserSession, version string, tools []string, q onlineQuery) reply {
	if !slices.Contains(tools, q.Tool) || q.Supplier != nil && (q.Tool != "sup.v_ab.list" || strings.TrimSpace(*q.Supplier) == "" || !slices.Contains(tools, "sup.v_ab.by-id")) {
		return reply{State: "denied"}
	}
	check := func() string {
		if q.Supplier != nil {
			if state := h.onlinePolicy(ctx, "sup.v_ab.by-id"); state != "allow" {
				return state
			}
		}
		return h.onlinePolicy(ctx, q.Tool)
	}
	if state := check(); state != "allow" {
		return reply{State: state}
	}
	var result any
	var err error
	switch q.Tool {
	case "sup.v_ab.list":
		supplier := ""
		if q.Supplier != nil {
			supplier = *q.Supplier
		}
		result, err = h.service.BrowserReceipts(ctx, p, q.Arguments, supplier)
	case "sup.v_ab.by-id":
		result, err = h.service.BrowserReceipt(ctx, p, q.Arguments)
	case "ebm.pay.DX.parties", "ebm.pay.DX.bills":
		result, err = h.service.OpenPayables(ctx, p, strings.TrimPrefix(q.Tool, "ebm.pay.DX."), q.Arguments)
	default:
		result, err = h.service.PurchaseRead(ctx, p, q.Tool, q.Arguments)
	}
	if err != nil {
		return failure(err)
	}
	return h.releaseRead(ctx, p, version, q.Tool != "sup.v_ab.list" && q.Tool != "sup.v_ab.by-id", check, result)
}

func (h *host) releaseRead(ctx context.Context, p oit.BrowserSession, version string, csrf bool, policy func() string, result any) reply {
	if err := h.service.CheckBrowser(ctx, p, csrf); err != nil {
		return failure(err)
	}
	if h.sync(ctx) != nil || h.Version != version {
		return reply{State: "unavailable"}
	}
	if state := policy(); state != "allow" {
		return reply{State: state}
	}
	return reply{State: "ok", Result: result}
}

type agentQuery struct {
	Action, Module, Ledger string
	onlineQuery
}

type trustedLogin struct {
	browserLogin
	Context struct {
		Filters  payableScope
		Document string
		Purchase *oit.AACheck
	}
}

func (h *host) sandboxRead(ctx context.Context, login trustedLogin, version string, q agentQuery) reply {
	d := login.Data
	if q.Module == "excel" || q.Module == "nextcloud" {
		return h.workbook(ctx, login, version, q)
	}
	if q.Module == "rep_ds" {
		f := login.Context.Filters
		if f.Ledger != q.Ledger || f.Report != "ds_012" || !f.PayableFilters.Valid() {
			return reply{State: "denied"}
		}
		p := h.payableLogin(q.Ledger, d.Operator.ID, login.browserLogin)
		if q.Action == "catalog" {
			return h.payableCatalog(ctx, p)
		}
		if q.Tool != h.Payables.Tool || q.Supplier != nil || len(q.Arguments) != 2 {
			return reply{State: "denied"}
		}
		return h.queryPayables(ctx, p, payableRequest{Filters: f, Arguments: oit.PayableFilters{Supplier: q.Arguments["supplier"], DueThrough: q.Arguments["due_through"]}})
	}
	if q.Action == "catalog" {
		r, _ := h.browserCatalog(ctx, q.Ledger, d.Operator.ID, q.Module, login.browserLogin, false)
		return r.reply
	}
	// Call authorization runs independently of discovery. Check only this
	// operation (and by-id for a supplier intersection), not the whole module.
	r := h.candidates(q.Module, login.browserLogin)
	p := h.browserSession(login.browserLogin)
	return h.onlineCall(ctx, p, version, r.Tools, q.onlineQuery)
}

// Only the host pipe replaces the login. One serial loop owns the release
// and the active session, including during each tool request.
func (h *host) freehandOnline(ctx context.Context, ledger, operator string, in *json.Decoder, out *json.Encoder) error {
	offer, err := purchasePipe()
	if err != nil {
		return err
	}
	if offer != nil {
		defer offer.conn.Close()
	}
	var purchase *purchaseOffer
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	requests := make(chan []byte)
	responses := make(chan reply)
	done := make(chan error, 1)
	go func() {
		done <- h.sandboxClient(ctx, func(line []byte) reply {
			select {
			case requests <- line:
			case <-ctx.Done():
				return reply{State: "unavailable"}
			}
			return <-responses
		})
	}()
	logins := make(chan trustedLogin)
	readErr := make(chan error, 1)
	go func() {
		for {
			var next trustedLogin
			if err := in.Decode(&next); err != nil {
				readErr <- err
				return
			}
			select {
			case logins <- next:
			case <-ctx.Done():
				return
			}
		}
	}()
	var active trustedLogin
	version := ""
	handle := func(line []byte) reply {
		var q agentQuery
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&q) != nil || decoder.Decode(new(any)) != io.EOF || q.Ledger != ledger ||
			(q.Action != "catalog" && q.Action != "call") || q.Action == "catalog" && (q.Tool != "" || q.Arguments != nil || q.Supplier != nil) {
			return reply{State: "invalid"}
		}
		if version == "" || h.sync(ctx) != nil || version != h.Version {
			active = trustedLogin{}
			version = ""
			return reply{State: "unavailable"}
		}
		var r reply
		if purchase != nil && q.Module == "sup" && q.Tool == purchase.tool() {
			r = purchase.call(ctx, h, active, q)
		} else {
			r = h.sandboxRead(ctx, active, version, q)
			if purchase != nil && q.Module == "sup" && q.Action == "catalog" && r.State == "ok" && purchase.available(ctx, h, active) {
				r.Tools = append(r.Tools, purchase.tool())
			}
		}
		if r.State == "unavailable" || r.State == "denied" && q.Action == "call" {
			active = trustedLogin{}
			version = ""
		}
		return r
	}
	for {
		select {
		case err := <-done:
			return err
		case err := <-readErr:
			cancel()
			<-done
			if err == io.EOF {
				return nil
			}
			return err
		case line := <-requests:
			responses <- handle(line)
		case next := <-logins:
			purchase = nil
			active = trustedLogin{}
			version = ""
			state := "unavailable"
			if h.sync(ctx) == nil {
				if _, err := h.session(ctx, ledger, operator, next.browserLogin, next.Data.CSRFToken != ""); err == nil {
					active = next
					if offer != nil && next.Context.Purchase != nil {
						purchase = offer
						purchase.check = *next.Context.Purchase
					}
					version = h.Version
					state = "ok"
				} else {
					state = failure(err).State
				}
			}
			offer = nil // Re-login cannot claim a prior terminal or execution.
			if err := out.Encode(reply{State: state}); err != nil {
				cancel()
				<-done
				return err
			}
		}
	}
}
