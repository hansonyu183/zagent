package main

import (
	"context"
	"encoding/json"
	"io"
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
			ReportFacts  map[string]struct{ Revision string }
			VoucherTypes []struct {
				Type, Group        string
				Material, Readable bool
			}
		}
		Permissions struct {
			Resources map[string]struct {
				Read       bool
				Operations map[string]bool
			}
		}
	}
}

type loginReply struct {
	reply
	Gap      string   `json:"gap,omitempty"`
	Unmapped []string `json:"unmapped,omitempty"`
}

func (h *host) loginCatalog(ctx context.Context, ledger, module string, in *json.Decoder, out *json.Encoder) error {
	for {
		// A new destination per login prevents JSON map entries surviving re-login.
		var login browserLogin
		if err := in.Decode(&login); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if err := out.Encode(h.forLogin(ctx, ledger, module, login)); err != nil {
			return err
		}
	}
}

func (h *host) forLogin(ctx context.Context, ledger, module string, login browserLogin) loginReply {
	if h.sync(ctx) != nil {
		return loginReply{reply: reply{State: "unavailable"}, Gap: "model"}
	}
	if module == "rep_ds" {
		p := h.payableLogin(ledger, login.Data.Operator.ID, login)
		return loginReply{reply: h.payableCatalog(ctx, p)}
	}
	result, p := h.browserCatalog(ctx, ledger, login.Data.Operator.ID, module, login)
	if module != "sup" || result.Gap != "" {
		return result
	}
	if !login.Data.Permissions.Resources["voucher-type-AB"].Operations["get"] {
		return result
	}
	if h.policy(ctx) == "allow" {
		offline := h.catalog(ctx, p.Ledger)
		if offline.State == "ok" {
			result.State = "ok"
			result.Tools = append(result.Tools, offline.Tools...)
		}
	}
	return result
}

func (h *host) browserCatalog(ctx context.Context, ledger, operator, module string, login browserLogin) (loginReply, oit.BrowserSession) {
	var p oit.BrowserSession
	r := h.projection(ledger, operator, module, login)
	if r.Gap != "" {
		return r, p
	}
	d := login.Data
	p = oit.BrowserSession{Binding: oit.Binding{Agent: h.agent, Identity: oit.Identity{Ledger: ledger, Operator: operator}}, Token: d.Token, CSRF: d.CSRFToken, Model: login.Model, Expires: d.AbsoluteExpiresAt}
	if err := h.service.CheckBrowser(ctx, p, module == "ebm"); err != nil {
		return loginReply{reply: failure(err), Gap: "identity"}, p
	}
	for _, item := range h.Reads {
		rights := d.Permissions.Resources[item.Resource]
		if item.Module == module && rights.Read && rights.Operations[item.Operation] && h.onlinePolicy(ctx, item.Tool) == "allow" {
			r.Tools = append(r.Tools, item.Tool)
		}
	}
	if len(r.Tools) > 0 {
		r.State = "ok"
	}
	return r, p
}

func (h *host) projection(ledger, operator, module string, login browserLogin) loginReply {
	if login.Model != h.Model {
		return loginReply{reply: reply{State: "unavailable"}, Gap: "model"}
	}
	d := login.Data
	denied := func(gap string) loginReply { return loginReply{reply: reply{State: "denied"}, Gap: gap} }
	if login.Code == nil || *login.Code != 0 || d.Ledger.ID != ledger || operator == "" || d.Operator.ID != operator || d.Token == "" {
		return denied("identity")
	}
	if module == "ebm" {
		return loginReply{reply: reply{State: "denied"}}
	}
	if module != h.Module || d.Routes["voucher:"+h.Voucher] != h.Module+"/"+h.Object {
		return denied("route")
	}
	found := false
	for _, v := range d.Application.VoucherTypes {
		if v.Type == h.Voucher {
			if found || v.Group != h.Module || !v.Material || !v.Readable {
				return denied("projection")
			}
			found = true
		}
	}
	if !found {
		return denied("projection")
	}
	rights := d.Permissions.Resources["voucher-type-"+h.Voucher]
	if !rights.Read || !rights.Operations["get"] && !rights.Operations["query"] {
		return denied("permissions")
	}
	result := loginReply{reply: reply{State: "denied"}}
	if rights.Operations["get"] {
		result.Unmapped = append(result.Unmapped, h.BrowserReads["get"]...)
	}
	if rights.Operations["query"] {
		result.Unmapped = append(result.Unmapped, h.BrowserReads["query"]...)
	}
	return result
}
