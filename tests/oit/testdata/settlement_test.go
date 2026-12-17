// Compiled only by tests.oit.payment_flows in a disposable cluster.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The fixture fixes the finance subject and scope. No collaboration approval
// or recipient is synthesized, and no result is sent to another principal.
func (h *host) allocationProbe(ctx context.Context, login browserLogin, scope oit.AllocationScope) ([]oit.Allocation, error) {
	p, err := h.session(ctx, "east", "worker", login, true)
	if err != nil {
		return nil, err
	}
	rights := login.Data.Permissions.Resources["party-ledgers:party:DX:flows"]
	policy := func() string { return h.onlinePolicy(ctx, "ebm.pay.C.flows") }
	if !rights.Read || !rights.Operations["query"] || policy() != "allow" {
		return nil, oit.ErrDenied
	}
	rows, err := h.service.Allocations(ctx, p, scope)
	if err != nil {
		return nil, err
	}
	if h.releaseRead(ctx, p, h.Version, true, policy, nil).State != "ok" {
		return nil, oit.ErrDenied
	}
	return rows, nil
}

func TestPaymentAllocation(t *testing.T) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, "")
	must(err)
	defer db.Close()
	east, err := pgxpool.New(ctx, "dbname=east default_transaction_read_only=on")
	must(err)
	defer east.Close()
	_, err = db.Exec(ctx, governance.Schema+`
 INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES('finance','test','east','worker',true);
 INSERT INTO gov_templates VALUES('read','{"tool:oit":"allow"}');
 INSERT INTO gov_assignments VALUES('agent:finance','read');`)
	must(err)
	ids, err := oit.New(ctx, db, oittest.Server, nil, nil)
	must(err)
	h := host{agent: "finance", db: db, service: ids}
	must(h.sync(ctx))
	b := oit.Binding{Agent: h.agent, Identity: oit.Identity{Ledger: "east", Operator: "worker"}}
	must(ids.Reserve(ctx, b, oit.User, true))
	raw, err := json.Marshal(oittest.BrowserLogin(t, h.Model, b.Ledger, b.Operator))
	must(err)
	var login browserLogin
	must(json.Unmarshal(raw, &login))
	must(ids.Connect(ctx, b, login.Data.Token))
	catalog, p := h.browserCatalog(ctx, b.Ledger, b.Operator, "ebm", login, false)
	for _, tool := range []string{"ebm.pay.F.flows", "ebm.pay.C.flows"} {
		if slices.Contains(catalog.Tools, tool) || h.onlineCall(ctx, p, h.Version, catalog.Tools, onlineQuery{Tool: tool}).State != "denied" {
			t.Fatal("candidate exposed")
		}
	}
	scope := oit.AllocationScope{Party: "S1", Brand: "B1", From: "20260101", Through: "20260103", BillID: 101}
	rows, err := h.allocationProbe(ctx, login, scope)
	must(err)
	var fact oit.Allocation
	must(east.QueryRow(ctx, `SELECT voucher_id,item_id,bill_id,create_voucher_no,voucher_no,create_voucher_date,amount::text
 FROM isolated.ebm_io WHERE eba_id='S1' AND ebm_brand_id='B1' AND bill_type='C' AND bill_oper_type='B'
 AND voucher_type='DB' AND bill_id=101 AND create_voucher_date BETWEEN '20260101' AND '20260103'`).Scan(
		&fact.VoucherID, &fact.ItemID, &fact.BillID, &fact.VoucherNumber, &fact.BillNumber, &fact.Date, &fact.Amount))
	if len(rows) != 1 || rows[0] != fact || fact.Amount != "30.00" {
		t.Fatal("allocation mismatch")
	}
	t.Logf("C/B allocation only: %s item %d -> bill %d %s amount %s", fact.VoucherNumber, fact.ItemID, fact.BillID, fact.BillNumber, fact.Amount)
	// A visible row in the database need not be visible to this user.
	must(east.QueryRow(ctx, `SELECT 1 FROM isolated.ebm_io WHERE eba_id='S2' AND bill_id=102 AND bill_type='C' AND bill_oper_type='B'`).Scan(nil))
	hidden := scope
	hidden.Party, hidden.BillID = "S2", 102
	if got, err := h.allocationProbe(ctx, login, hidden); !errors.Is(err, oit.ErrUnavailable) || len(got) != 0 {
		t.Fatal("scope gap must stay unknown")
	}
	login.Data.CSRFToken = "mismatch"
	if got, err := h.allocationProbe(ctx, login, scope); !errors.Is(err, oit.ErrDenied) || len(got) != 0 {
		t.Fatal("wrong online proof admitted")
	}
	t.Log("hidden bill unknown, wrong CSRF denied, F/C absent from tools")
}
