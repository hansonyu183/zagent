package main

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/hansonyu183/zagent/internal/oit"
)

// One trusted host invocation, never a tool in the sandbox catalog.
func (h *host) aaCheck(ctx context.Context, ledger, operator string, in *json.Decoder) reply {
	var login browserLogin
	var q oit.AACheck
	if in.Decode(&login) != nil {
		return reply{State: "invalid"}
	}
	in.DisallowUnknownFields()
	if in.Decode(&q) != nil {
		return reply{State: "invalid"}
	}
	return h.verifyAA(ctx, ledger, operator, login, q, nil)
}

func (h *host) verifyAA(ctx context.Context, ledger, operator string, login browserLogin, q oit.AACheck, source *any) reply {
	if h.sync(ctx) != nil {
		return reply{State: "unavailable"}
	}
	version := h.Version
	rights := login.Data.Permissions.Resources
	if login.Data.Routes["voucher:AB"] != "sup/v_ab" || !rights["voucher-type-AB"].Read || !rights["voucher-type-AA"].Read {
		return reply{State: "denied"}
	}
	check := func() bool {
		if source != nil && q.Action == "create-from-aa" {
			for _, name := range []string{"sup.v_ab.definition", "sup.v_ab.numbering"} {
				if h.onlinePolicy(ctx, name) != "allow" {
					return false
				}
			}
		}
		return h.onlinePolicy(ctx, "sup.v_ab."+q.Action) == "confirm" && h.onlinePolicy(ctx, "sup.v_ab.source") == "allow"
	}
	if !slices.Contains([]string{"create-from-aa", "edit", "send", "withdraw", "approve", "unapprove"}, q.Action) || !check() {
		return reply{State: "denied"}
	}
	p, err := h.session(ctx, ledger, operator, login)
	if err != nil {
		return failure(err)
	}
	if err = h.service.CheckAA(ctx, p, q); err != nil {
		if q.Phase == "result" {
			return reply{State: "unresolved"}
		}
		return failure(err)
	}
	if source != nil {
		*source, err = h.service.AASource(ctx, p, q)
		if err != nil {
			return failure(err)
		}
	}
	if h.sync(ctx) != nil || version != h.Version || !check() || h.service.CheckBrowser(ctx, p) != nil {
		return reply{State: "unavailable"}
	}
	if q.Phase == "permission" {
		return reply{State: "confirmation-required"}
	}
	return reply{State: "snapshot-matched"}
}

func (h host) canReadPosting(ctx context.Context) bool {
	return h.onlinePolicy(ctx, "sup.v_ab.by-number") == "allow" && h.onlinePolicy(ctx, "sup.v_ab.posting") == "allow"
}
