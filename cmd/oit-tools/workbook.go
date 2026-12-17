package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"slices"

	"github.com/hansonyu183/zagent/internal/toolkit"
)

// This is a local file tool, not an OIT export or an offline operation.
func (h *host) workbook(ctx context.Context, login trustedLogin, version string, q agentQuery) reply {
	l := toolkit.Library{DB: h.db, Runtime: toolkit.Runtime{Socket: os.Getenv("ZAGENT_SOCKET")}, DirectoryFile: os.Getenv("ZAGENT_TOOL_DIRECTORY")}
	if q.Action == "catalog" {
		r, _ := h.browserCatalog(ctx, q.Ledger, login.Data.Operator.ID, "ebm", login.browserLogin, false)
		if r.State != "ok" || !slices.Contains(r.Tools, "ebm.pay.DX.parties") || !slices.Contains(r.Tools, "ebm.pay.DX.bills") || !l.DXAvailable(ctx, h.agent, h.container) {
			return reply{State: "denied"}
		}
		return reply{State: "ok", Tools: []string{toolkit.DXExcel}}
	}
	through := q.Arguments["through"]
	if q.Tool != toolkit.DXExcel || q.Supplier != nil || len(q.Arguments) != 2 || through == "" || q.Arguments["target"] != toolkit.DXTarget {
		return reply{State: "invalid"}
	}
	type sheet struct {
		Through        string
		Parties, Bills any
	}
	book := struct {
		Ledger string
		Sheets []sheet
	}{Ledger: q.Ledger}
	tools := h.candidates("ebm", login.browserLogin).Tools
	p := h.browserSession(login.browserLogin)
	for _, date := range []string{"", through} {
		args := map[string]string{}
		if date != "" {
			args["through"] = date
		}
		read := func(tool string) reply {
			return h.onlineCall(ctx, p, version, tools, onlineQuery{Tool: tool, Arguments: args})
		}
		parties := read("ebm.pay.DX.parties")
		if parties.State != "ok" {
			return parties
		}
		bills := read("ebm.pay.DX.bills")
		if bills.State != "ok" {
			return bills
		}
		book.Sheets = append(book.Sheets, sheet{date, parties.Result, bills.Result})
	}
	var payload bytes.Buffer
	z := gzip.NewWriter(&payload)
	if json.NewEncoder(z).Encode(book) != nil || z.Close() != nil {
		return reply{State: "unavailable"}
	}
	receipt, err := l.WriteDX(ctx, h.agent, h.container, payload.Bytes())
	if err != nil {
		if toolkit.Code(err) == 403 {
			return reply{State: "denied"}
		}
		return reply{State: "unavailable"}
	}
	return reply{State: "ok", Result: map[string]string{"target": toolkit.DXTarget, "sha256": receipt.Digest}}
}
