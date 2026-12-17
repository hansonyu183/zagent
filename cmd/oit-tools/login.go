package main

import (
	"context"
	"encoding/json"
	"io"
	"slices"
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
	result, _ := h.browserCatalog(ctx, ledger, login.Data.Operator.ID, module, login, true)
	return result
}

func (h *host) browserCatalog(ctx context.Context, ledger, operator, module string, login browserLogin, includeOffline bool) (loginReply, oit.BrowserSession) {
	native := module == "sup" && len(h.Purchase) > 0 && login.Data.CSRFToken != ""
	p, err := h.session(ctx, ledger, operator, login, module == "ebm" || native)
	if err != nil {
		gap := "identity"
		if login.Model != h.Model {
			gap = "model"
		}
		return loginReply{reply: failure(err), Gap: gap}, p
	}
	r := h.candidates(module, login)
	r.Tools = slices.DeleteFunc(r.Tools, func(tool string) bool { return h.onlinePolicy(ctx, tool) != "allow" })
	if includeOffline && module == "sup" && r.Gap == "" && login.Data.Permissions.Resources["voucher-type-AB"].Operations["get"] && h.policy(ctx) == "allow" {
		r.Tools = append(r.Tools, h.catalog(ctx, p.Ledger).Tools...)
	}
	if len(r.Tools) > 0 {
		r.State = "ok"
		r.Gap = ""
	}
	return r, p
}

func (h *host) candidates(module string, login browserLogin) loginReply {
	r := h.projection(module, login)
	d := login.Data
	if r.Gap == "" {
		for _, item := range h.Reads {
			rights := d.Permissions.Resources[item.Resource]
			if item.Module == module && rights.Read && rights.Operations[item.Operation] {
				r.Tools = append(r.Tools, item.Tool)
			}
		}
	}
	// Service reads require the AB route and all listed read bits. The AA
	// object need not have a browser route or a browser operations projection.
	if module == "sup" && d.CSRFToken != "" && d.Routes["voucher:AB"] == "sup/v_ab" {
		for _, item := range h.Purchase {
			allowed := true
			for _, resource := range item.Resources {
				allowed = allowed && d.Permissions.Resources[resource].Read
			}
			if allowed {
				r.Tools = append(r.Tools, item.Tool)
			}
		}
	}
	return r
}

func (h *host) browserSession(login browserLogin) oit.BrowserSession {
	d := login.Data
	return oit.BrowserSession{Binding: oit.Binding{Agent: h.agent, Identity: oit.Identity{Ledger: d.Ledger.ID, Operator: d.Operator.ID}}, Token: d.Token, CSRF: d.CSRFToken, Model: login.Model, Expires: d.AbsoluteExpiresAt}
}

func (h *host) session(ctx context.Context, ledger, operator string, login browserLogin, csrf bool) (oit.BrowserSession, error) {
	d := login.Data
	if login.Model != h.Model {
		return oit.BrowserSession{}, oit.ErrUnavailable
	}
	if login.Code == nil || *login.Code != 0 || ledger != d.Ledger.ID || operator == "" || operator != d.Operator.ID {
		return oit.BrowserSession{}, oit.ErrDenied
	}
	p := h.browserSession(login)
	return p, h.service.CheckBrowser(ctx, p, csrf)
}

func (h *host) projection(module string, login browserLogin) loginReply {
	d := login.Data
	denied := func(gap string) loginReply { return loginReply{reply: reply{State: "denied"}, Gap: gap} }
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
