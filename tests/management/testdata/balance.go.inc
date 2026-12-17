package collaboration_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"testing"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestBalance(t *testing.T) {
	// SETUP
	const op = "operation:oit:rep_ds.ds_012.query"
	check(commit(func(tx pgx.Tx) error {
		_, e := governance.SaveTemplate(ctx, tx, governance.Template{Name: "read", Rules: map[string]string{"tool:scheduler": "allow", "tool:oit": "allow"}})
		if e != nil {
			return e
		}
		_, e = governance.Assign(ctx, tx, governance.Assignment{Scope: "agent:finance", Template: "read"})
		return e
	}))
	filters := map[string]string{"ledger": "trial", "report": "ds_012", "supplier": "S1", "due_through": "2026-01-31"}
	scope := collaboration.Scope{Origin: "采购自办", Purpose: "核对应付", Work: "只核对 ds_012 报表余额", Data: fmt.Sprintf("%s %s %s 单据日期从 2025-10-01 起，到期日不晚于 %s", filters["ledger"], filters["report"], filters["supplier"], filters["due_through"]), Operation: "只读", Expected: "仅 ds_012 报表余额合计"}
	ask := func(from, to, event string) (string, collaboration.Request) {
		ref := batch(to, event)
		var id string
		check(commit(func(tx pgx.Tx) error {
			task, e := collaboration.RegisterTask(ctx, tx, ref)
			if e != nil {
				return e
			}
			id, e = collaboration.Ask(ctx, tx, from, to, task.ID, scope)
			return e
		}))
		var shown collaboration.Request
		check(commit(func(tx pgx.Tx) error {
			var e error
			shown, e = collaboration.Review(ctx, tx, id, users[to])
			return e
		}))
		if shown.Requester != from || shown.Responder != to || shown.Scope != scope || shown.Department == "" {
			t.Fatal("display mismatch")
		}
		return id, shown
	}
	key, sign := signer(t)
	decide := func(id string, shown collaboration.Request, action string) {
		i := collaboration.Intent{RequestID: id, Shown: shown, Action: action, Employee: users["finance"]}
		if action == "revoked" {
			check(commit(func(tx pgx.Tx) error {
				var e error
				i.Shown, e = collaboration.ReviewRevocation(ctx, tx, id, i.Employee)
				return e
			}))
		}
		proof := sign(i)
		check(commit(func(tx pgx.Tx) error { return collaboration.ApplySignedIntent(ctx, tx, i, key, proof) }))
	}
	bin := os.Getenv("ZA39_BIN") + "/oit-tools"
	raw, err := exec.Command(bin, "-contracts").Output()
	check(err)
	var contract struct {
		Model    string
		Payables struct{ Revision string }
	}
	check(json.Unmarshal(raw, &contract))
	login := oittest.BrowserLogin(t, contract.Model, "trial", "worker")
	t.Setenv(oit.PayablesSocket, os.Getenv("ZA39_BIN")+"/pay.sock")
	cmd := exec.Command(bin, "-payables", "finance", "trial", "worker")
	cmd.Env = []string{"PGDATABASE=" + name, "OIT_URL=" + oittest.Server}
	for _, k := range []string{"PATH", "PGHOST", "PGPORT", "PGUSER", "PGPASSWORD", "OIT_RELEASE_REPO", oit.PayablesSocket} {
		cmd.Env = append(cmd.Env, k+"="+os.Getenv(k))
	}
	in, err := cmd.StdinPipe()
	check(err)
	out, err := cmd.StdoutPipe()
	check(err)
	check(cmd.Start())
	defer func() { in.Close(); check(cmd.Wait()) }()
	enc, dec := json.NewEncoder(in), json.NewDecoder(out)
	call := func(q any, state string) *oit.PayableResult {
		t.Helper()
		check(enc.Encode(q))
		var r struct {
			State  string
			Result *oit.PayableResult
		}
		check(dec.Decode(&r))
		if r.State != state || state != "ok" && r.Result != nil {
			t.Fatalf("tool %s want %s", r.State, state)
		}
		return r.Result
	}
	call(login, "ok")
	// Test host only. The caller supplies the authenticated receiving Agent.
	// No arbitrary payload, row, or field list can cross this local handoff.
	type projection struct{ To, Balance string }
	var sent []projection
	queries := 0
	perform := func(id string, shown collaboration.Request, to, supplier, state string, beforeRelease func()) error {
		t.Helper()
		admit := func(tx pgx.Tx) error {
			got, e := collaboration.Approved(ctx, tx, id, shown.TaskID, "finance")
			if e != nil {
				return e
			}
			if got != shown || got.Requester != to || got.Scope != scope {
				return governance.Forbidden
			}
			return nil
		}
		if e := commit(admit); e != nil {
			return e
		}
		queries++
		result := call(map[string]any{"filters": filters, "arguments": oit.PayableFilters{Supplier: supplier, DueThrough: filters["due_through"]}}, state)
		if result == nil {
			return oit.ErrDenied
		}
		if len(result.Rows) != 1 {
			t.Fatal("wrong report")
		}
		if beforeRelease != nil {
			beforeRelease()
		}
		return commit(func(tx pgx.Tx) error {
			if e := admit(tx); e != nil {
				return e
			}
			sent = append(sent, projection{to, result.Totals["balance"]})
			return nil
		})
	}
	id, shown := ask("procurement", "finance", "balance")
	blocked := func(id string, display collaboration.Request, to string) {
		t.Helper()
		n := queries
		denied(perform(id, display, to, "S1", "ok", nil))
		if queries != n {
			t.Fatal("read without approval")
		}
	}
	blocked(id, shown, "procurement")
	rejected, r := ask("procurement", "finance", "refused")
	decide(rejected, r, "rejected")
	blocked(rejected, r, "procurement")
	cancelled, c := ask("procurement", "finance", "cancelled")
	check(commit(func(tx pgx.Tx) error { return collaboration.Cancel(ctx, tx, cancelled, "procurement") }))
	blocked(cancelled, c, "procurement")
	decide(id, shown, "approved")
	blocked(id, shown, "finance")
	other := shown
	other.Scope.Expected = "是否已付"
	blocked(id, other, "procurement")
	follow, forward := ask("finance", "procurement", "new")
	for _, request := range []string{follow, id} {
		denied(commit(func(tx pgx.Tx) error {
			_, e := collaboration.Approved(ctx, tx, request, forward.TaskID, forward.Responder)
			return e
		}))
	}
	if e := perform(id, shown, "procurement", "S2", "invalid", nil); !errors.Is(e, oit.ErrDenied) {
		t.Fatal("supplier substitution", e)
	}
	check(perform(id, shown, "procurement", "S1", "ok", nil))
	denied(commit(func(tx pgx.Tx) error { return scheduler.Allowed(ctx, tx, "procurement", op) }))
	ledger, err := pgx.Connect(ctx, "dbname="+name+"_east")
	check(err)
	defer ledger.Close(ctx)
	var amount string
	check(ledger.QueryRow(ctx, `SELECT (sum(amount-finish_amount)/100)::numeric(15,4)::text FROM isolated.ebm_bill b JOIN isolated.sup s ON s.sup_id=b.eba_id WHERE b.eba_id='S1' AND b.state='A' AND b.bill_type='C' AND s.service_id='01' AND voucher_date>='20251001' AND to_date(voucher_date,'YYYYMMDD')+owe_time_limit <= date '2026-01-31'`).Scan(&amount))
	if amount != "10.0000" || len(sent) != 1 || sent[0] != (projection{"procurement", amount}) {
		t.Fatal("SQL mismatch")
	}
	// Separate browser request against the original report handler.
	body := fmt.Sprintf(`{"revision":%q,"executionId":%q,"parameters":{"supplier":{"checked":true,"value":"S1"},"due_through":{"checked":true,"value":"2026-01-31"}}}`, contract.Payables.Revision, fmt.Sprintf("%x", rand.Text()[:16]))
	api := func(session map[string]any, status int) {
		d := session["data"].(map[string]any)
		req, e := http.NewRequest("POST", oittest.Server+"/api/v1/rep_ds/ds_ds_012/query", bytes.NewBufferString(body))
		check(e)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-OIT-Ledger", "trial")
		req.Header.Set("X-OIT-Model-Version", contract.Model)
		req.Header.Set("Authorization", "Bearer "+d["token"].(string))
		req.Header.Set("X-CSRF-Token", d["csrfToken"].(string))
		res, e := http.DefaultClient.Do(req)
		check(e)
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("independent report HTTP %d want %d", res.StatusCode, status)
		}
		if status == 200 {
			var data struct{ Data oit.PayableResult }
			check(json.NewDecoder(res.Body).Decode(&data))
			if data.Data.Totals["balance"] != amount {
				t.Fatal("API mismatch")
			}
		}
	}
	api(login, 200)
	api(oittest.BrowserLogin(t, contract.Model, "trial", "manager"), 403)

	late, display := ask("procurement", "finance", "revoked")
	decide(late, display, "approved")
	denied(perform(late, display, "procurement", "S1", "ok", func() { decide(late, display, "revoked") }))
	blocked(late, display, "procurement")
	lost, allowed := ask("procurement", "finance", "lost")
	decide(lost, allowed, "approved")
	_, err = ledger.Exec(ctx, "DELETE FROM isolated.mup_role_priv WHERE priv_obj_id='ebm_rep.pay'")
	check(err)
	if e := perform(lost, allowed, "procurement", "S1", "denied", nil); !errors.Is(e, oit.ErrDenied) {
		t.Fatal("lost source permission", e)
	}
	if len(sent) != 1 {
		t.Fatal("unexpected disclosure")
	}
	var states string
	check(db.QueryRow(ctx, `SELECT string_agg(b.occurrence||'='||r.state,',' ORDER BY b.occurrence)
 FROM collaboration_requests r JOIN collaboration_tasks t ON t.id=r.task_id
 JOIN scheduler_batches b ON b.id=t.batch_id`).Scan(&states))
	if states != "balance=approved,cancelled=cancelled,lost=approved,new=pending,refused=rejected,revoked=revoked" {
		t.Fatal("wrong decision records", states)
	}
	t.Log(states)
	t.Log("one approved balance matched API and SQL, revoked in-flight result withheld, finance lost source access")
}
