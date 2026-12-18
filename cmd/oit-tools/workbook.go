package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/toolkit"
)

type dxSheet struct {
	Through        string
	Parties, Bills []oit.OpenItem
}

// Both destinations consume the same authorized DX views. Never switch targets on error.
func (h *host) workbook(ctx context.Context, login trustedLogin, version string, q agentQuery) reply {
	l := toolkit.Library{DB: h.db, Runtime: toolkit.Runtime{Socket: os.Getenv("ZAGENT_SOCKET")}, DirectoryFile: os.Getenv("ZAGENT_TOOL_DIRECTORY")}
	tool, target := toolkit.DXExcel, toolkit.DXTarget
	cloud := q.Module == toolkit.Nextcloud
	if cloud {
		tool, target = toolkit.Nextcloud, login.Context.Document
		if !strings.HasSuffix(target, ".csv") {
			return reply{State: "denied"}
		}
	}
	if q.Action == "catalog" {
		r, _ := h.browserCatalog(ctx, q.Ledger, login.Data.Operator.ID, "ebm", login.browserLogin, false)
		if r.State != "ok" || !slices.Contains(r.Tools, "ebm.pay.DX.parties") || !slices.Contains(r.Tools, "ebm.pay.DX.bills") {
			return reply{State: "denied"}
		}
		if cloud && !l.NextcloudAvailable(ctx, h.agent, h.container, target) || !cloud && !l.DXAvailable(ctx, h.agent, h.container) {
			return reply{State: "denied"}
		}
		return reply{State: "ok", Tools: []string{tool}}
	}
	through := q.Arguments["through"]
	if q.Tool != tool || q.Supplier != nil || len(q.Arguments) != 2 || through == "" || q.Arguments["target"] != target {
		return reply{State: "invalid"}
	}
	book := struct {
		Ledger string
		Sheets []dxSheet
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
		book.Sheets = append(book.Sheets, dxSheet{date, parties.Result.([]oit.OpenItem), bills.Result.([]oit.OpenItem)})
	}
	var receipt toolkit.Receipt
	var err error
	if cloud {
		receipt, err = l.CreateDocument(ctx, h.agent, h.container, target, cloudCSV(book.Ledger, book.Sheets))
	} else {
		var payload bytes.Buffer
		z := gzip.NewWriter(&payload)
		if json.NewEncoder(z).Encode(book) != nil || z.Close() != nil {
			return reply{State: "unavailable"}
		}
		receipt, err = l.WriteDX(ctx, h.agent, h.container, payload.Bytes())
	}
	if err != nil {
		if toolkit.Code(err) == 403 {
			return reply{State: "denied"}
		}
		return reply{State: "unavailable"}
	}
	return reply{State: "ok", Result: map[string]string{"target": target, "sha256": receipt.Digest}}
}

// Keep identifiers as text, including untrusted spreadsheet formula prefixes.
func cloudCSV(ledger string, sheets []dxSheet) []byte {
	var buf bytes.Buffer
	buf.WriteString("\xef\xbb\xbf")
	w := csv.NewWriter(&buf)
	w.UseCRLF = true
	w.Write([]string{"账套", "范围", "截止日", "币种", "来源", "供应商", "笔数", "账单 ID", "金额", "已核销", "未结余额"})
	text := func(v string) string {
		if a := strings.TrimSpace(v); a != "" && strings.ContainsAny(a[:1], "=+-@") {
			return "'" + v
		}
		return v
	}
	for _, s := range sheets {
		cutoff := s.Through
		if cutoff == "" {
			cutoff = "当前"
		}
		write := func(view string, rows []oit.OpenItem) {
			for _, r := range rows {
				count, bill := "", ""
				if view == "parties" {
					count = strconv.Itoa(r.Count)
				} else {
					bill = strconv.FormatInt(r.BillID, 10)
				}
				w.Write([]string{text(ledger), "C / DX 可见供应商未结", cutoff, "未提供，不折算", "/api/v1/ebm/ebm_rep.pay/books/" + view + "/read", text(r.PartyID), count, bill, text(r.Amount), text(r.Settled), text(r.Balance)})
			}
		}
		write("parties", s.Parties)
		write("bills", s.Bills)
	}
	w.Flush()
	return buf.Bytes()
}
