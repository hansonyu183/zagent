//go:build oit_wait

package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/abgate"
	"github.com/hansonyu183/zagent/internal/management"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCurrentHost(t *testing.T) {
	dir := os.Getenv("ZA45_CURRENT_TEST")
	if dir == "" || dir != os.Getenv("PGHOST") || os.Getenv("PGDATABASE") != "za45current" {
		t.Skip("requires private disposable za45current")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, "")
	check(err)
	defer db.Close()
	check(management.Register(http.NewServeMux(), db, "synthetic"))
	var changed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/_session":
			io.WriteString(w, `{"ledger":"east","operator":"buyer","csrfVerified":true}`)
		case "POST /api/v1/sup/v_ab/permissions":
			io.WriteString(w, `{"verified":"permission"}`)
		case "GET /api/v1/sup/v_ab/definition":
			io.WriteString(w, `{"type":"AB","enabled":true,"material":true}`)
		case "GET /api/v1/sup/v_ab/numbering/20260101":
			io.WriteString(w, `{"number":"AB-1"}`)
		case "GET /api/v1/sup/v_ab/sources/AA-1/1":
			if changed.Load() {
				io.WriteString(w, `{"number":"AA-1","itemId":1,"voucherId":1,"remainingInput":"2"}`)
				return
			}
			io.WriteString(w, `{"number":"AA-1","itemId":1,"voucherId":1,"remainingInput":"3"}`)
		default:
			t.Error("unexpected operation")
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	_, err = oit.New(ctx, db, srv.URL, nil, nil)
	check(err)
	_, err = db.Exec(ctx, `INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES ('buyer','a','east','buyer',true);
 INSERT INTO gov_templates VALUES ('buy','{"tool:oit":"allow","operation:oit:sup.v_ab.create-from-aa":"confirm"}');
 INSERT INTO gov_assignments VALUES ('agent:buyer','buy');
 INSERT INTO oit_agents VALUES ('buyer','user');
 INSERT INTO oit_bindings(ledger,operator,agent,is_primary,state) VALUES ('east','buyer','buyer',true,'active')`)
	check(err)
	socket := filepath.Join(dir, "current")
	t.Setenv("ZAGENT_CONFIRM_SOCKET", filepath.Join(dir, "receipts"))
	l, err := abgate.Listen(os.Getenv("ZAGENT_CONFIRM_SOCKET"))
	check(err)
	defer l.Close()
	go management.ServeReceipts(ctx, l, db)
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "oit-tools"), "-confirm-current")
	cmd.Env = append(os.Environ(), "ZAGENT_CONFIRM_CURRENT_SOCKET="+socket, "OIT_URL="+srv.URL, "OIT_DELEGATION_KEY="+strings.Repeat("aa", 32), "ZAGENT_OIT_SEAL_KEY="+strings.Repeat("bb", 32))
	cmd.Stderr = os.Stderr
	w, err := cmd.StdinPipe()
	check(err)
	r, err := cmd.StdoutPipe()
	check(err)
	check(cmd.Start())
	defer func() { w.Close(); check(cmd.Wait()) }()
	in, out := json.NewEncoder(w), json.NewDecoder(r)
	original := map[string]any{"Agent": "buyer", "Ledger": "east", "Operator": "buyer", "Check": oit.AACheck{Phase: "permission", Action: "create-from-aa", Number: "AB-1", SourceNumber: "AA-1", SourceID: 1, SourceItemID: 1, Date: "20260101", Quantity: "2"},
		"Login": map[string]any{"Model": "oit-application-model-28", "Code": 0, "Data": map[string]any{"Token": "session", "CSRFToken": "csrf", "AbsoluteExpiresAt": time.Now().Add(time.Minute), "Ledger": map[string]string{"ID": "east"}, "Operator": map[string]string{"ID": "buyer"}, "Routes": map[string]string{"voucher:AB": "sup/v_ab"}, "Permissions": json.RawMessage(`{"resources":{"voucher-type-AB":{"read":true},"voucher-type-AA":{"read":true}}}`)}}}
	check(in.Encode(map[string]any{"Mode": "begin", "Original": original}))
	var start, first, next struct{ State, Result string }
	check(out.Decode(&start))
	check(in.Encode(start.Result))
	check(out.Decode(&first))
	if first.State != "waiting" || first.Result == "" {
		t.Fatal("missing receipt", first.State)
	}
	read := func() string {
		c, err := net.DialTimeout("unix", socket, time.Second)
		check(err)
		defer c.Close()
		check(c.SetDeadline(time.Now().Add(5 * time.Second)))
		check(json.NewEncoder(c).Encode(start.Result))
		raw, err := io.ReadAll(c)
		check(err)
		return string(raw)
	}
	raw := read()
	var op management.OperationEvidence
	check(json.Unmarshal([]byte(raw), &op))
	if op.Operation != "operation:oit:sup.v_ab.create-from-aa" || op.Binding.Agent != "buyer" || strings.Contains(raw, "AA-1") || strings.Contains(raw, "session") {
		t.Fatal("wrong evidence")
	}
	check(in.Encode(map[string]any{"Mode": "resume", "Key": start.Result, "Original": original}))
	check(out.Decode(&next))
	if next != first {
		t.Fatal("changed receipt")
	}
	changed.Store(true)
	if read() != "" {
		t.Fatal("stale baseline")
	}
}
