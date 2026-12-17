package main

import (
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
	catalog, p := h.browserCatalog(ctx, ledger, operator, module, login)
	if err := out.Encode(catalog.reply); err != nil || catalog.State != "ok" {
		return err
	}
	version := h.Version
	in.DisallowUnknownFields()
	for {
		var q struct {
			Tool      string
			Arguments map[string]string
			Supplier  *string
		}
		if err := in.Decode(&q); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if !slices.Contains(catalog.Tools, q.Tool) || q.Supplier != nil && (q.Tool != "sup.v_ab.list" || strings.TrimSpace(*q.Supplier) == "" || !slices.Contains(catalog.Tools, "sup.v_ab.by-id")) {
			if err := out.Encode(reply{State: "denied"}); err != nil {
				return err
			}
			continue
		}
		check := func() string {
			if h.sync(ctx) != nil || version != h.Version {
				return "unavailable"
			}
			if q.Supplier != nil {
				if state := h.onlinePolicy(ctx, "sup.v_ab.by-id"); state != "allow" {
					return state
				}
			}
			return h.onlinePolicy(ctx, q.Tool)
		}
		if state := check(); state != "allow" {
			return out.Encode(reply{State: state})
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
			err = oit.ErrDenied
		}
		if err != nil {
			return out.Encode(failure(err))
		}
		if state := check(); state != "allow" {
			return out.Encode(reply{State: state})
		}
		if err := h.service.CheckBrowser(ctx, p, module == "ebm"); err != nil {
			return out.Encode(failure(err))
		}
		if err := out.Encode(struct {
			State  string `json:"state"`
			Result any    `json:"result"`
		}{"ok", result}); err != nil {
			return err
		}
	}
}
