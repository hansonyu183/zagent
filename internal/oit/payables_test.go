package oit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hansonyu183/zagent/tests/oit"
)

func TestOnlinePayables(t *testing.T) {
	if os.Getenv("ZA43_PAYABLES") != "1" {
		t.Skip("run tests/oit/identity.sh payables")
	}
	ctx := context.Background()
	db := toolDB(t)
	s, err := New(ctx, db, oittest.Server, nil, nil)
	must(t, err)
	b := Binding{"buyer", Identity{"east", "worker"}}
	must(t, s.Reserve(ctx, b, User, true))
	login := oittest.BrowserLogin(t, browserModel(t), b.Ledger, b.Operator)
	d := login["data"].(map[string]any)
	must(t, s.Connect(ctx, b, d["token"].(string)))
	if d["routes"].(map[string]any)["report:ds_012"] != "rep_ds/ds_ds_012" {
		t.Fatal("report not assembled")
	}
	socket := os.Getenv("ZA39_BIN") + "/pay.sock"
	t.Setenv(PayablesSocket, socket)
	cmd, _ := toolCommand(t, db, nil, "-payables", b.Agent, b.Ledger, b.Operator)
	cmd.Env = toolEnv() // No offline issuer or decryption keys.
	catalogCmd := exec.Command(cmd.Path, "-login-catalog", b.Agent, b.Ledger, "rep_ds")
	catalogCmd.Env = toolEnv()
	catalog := oittest.ToolStream[toolReply](t, catalogCmd)
	csrf := d["csrfToken"]
	delete(d, "csrfToken")
	if r := catalog(login); r.State != "denied" || len(r.Tools) > 0 {
		t.Fatal("no CSRF")
	}
	d["csrfToken"] = csrf
	if r := catalog(login); r.State != "ok" || len(r.Tools) != 1 || r.Tools[0] != "rep_ds.ds_012.query" {
		t.Fatal("online login catalog")
	}
	request := oittest.ToolStream[struct {
		State  string
		Tools  []string
		Result *PayableResult
	}](t, cmd)
	if r := request(login); r.State != "ok" || len(r.Tools) != 1 || r.Tools[0] != "rep_ds.ds_012.query" {
		t.Fatalf("payables not available: %s", r.State)
	}
	must(t, CheckPayables(ctx, b))
	other := b
	other.Operator = "manager"
	if CheckPayables(ctx, other) == nil {
		t.Fatal("another operator allowed")
	}
	// The real handler must reject even an authenticated caller without CSRF.
	req, err := http.NewRequest("POST", oittest.Server+"/api/v1/rep_ds/ds_ds_012/query", strings.NewReader("{}"))
	must(t, err)
	req.Header.Set("Authorization", "Bearer "+d["token"].(string))
	req.Header.Set("X-OIT-Model-Version", login["model"].(string))
	req.Header.Set("X-OIT-Ledger", b.Ledger)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("missing CSRF: HTTP %d", res.StatusCode)
	}
	args := PayableFilters{Supplier: "S1", DueThrough: "2026-01-31"}
	query := func(supplier string) any {
		return map[string]any{
			"filters":   map[string]string{"ledger": "east", "report": "ds_012", "supplier": "S1", "due_through": "2026-01-31"},
			"arguments": PayableFilters{Supplier: supplier, DueThrough: args.DueThrough},
		}
	}
	if r := request(query("S2")); r.State != "invalid" || r.Result != nil {
		t.Fatal("substituted supplier accepted")
	}
	east := database(t, "_east")
	var bill, due, balance string
	must(t, east.QueryRow(ctx, `SELECT b.bill_id::text,to_char(to_date(voucher_date,'YYYYMMDD')+owe_time_limit,'YYYYMMDD'),
 ((amount-finish_amount)/100)::numeric(15,4)::text FROM isolated.ebm_bill b JOIN isolated.sup s ON s.sup_id=b.eba_id
 WHERE b.eba_id=$1 AND b.state='A' AND b.bill_type='C' AND s.service_id='01' AND voucher_date>='20251001'
 AND to_date(voucher_date,'YYYYMMDD')+owe_time_limit <= $2::text::date`, args.Supplier, args.DueThrough).Scan(&bill, &due, &balance))
	r := request(query(args.Supplier))
	if r.State != "ok" || r.Result == nil || len(r.Result.Rows) != 1 || r.Result.Totals["balance"] != balance || balance != "10.0000" {
		t.Fatalf("query %s did not match independent SQL", r.State)
	}
	row := r.Result.Rows[0]
	if row["billId"] != bill || row["dueDate"] != due || row["supplierId"] != args.Supplier || row["balance"] != balance {
		t.Fatal("wrong payable row")
	}
	var duringPage func()
	if os.Getenv("ZA43_FREEHAND") != "" {
		login["context"] = query("S1")
		// Narrow the platform policy after the real handler produced page two.
		target, err := url.Parse(oittest.Server)
		must(t, err)
		proxy := httputil.NewSingleHostReverseProxy(target)
		var narrowed atomic.Bool
		proxy.ModifyResponse = func(res *http.Response) error {
			if res.Request.URL.Path == "/api/v1/rep_ds/ds_ds_012/results" && res.StatusCode == 200 {
				tag, err := db.Exec(ctx, `UPDATE gov_templates SET rules='{"tool:oit":"deny"}' WHERE name='reader'`)
				if err != nil {
					return err
				}
				narrowed.Store(tag.RowsAffected() == 1)
			}
			return nil
		}
		server := httptest.NewServer(proxy)
		t.Cleanup(server.Close)
		_, turn := agentLogin(t, cmd.Path, b, login, "OIT_URL="+server.URL)
		duringPage = func() {
			turn("rep_ds", "rep_ds.ds_012.query", map[string]string{"supplier": "S1", "due_through": args.DueThrough}, 403)
			if !narrowed.Load() {
				t.Fatal("second page not intercepted")
			}
		}
		const tool = "rep_ds.ds_012.query"
		if !slices.Equal(turn("rep_ds", "", nil, 200).Tools, []string{tool}) {
			t.Fatal("report catalog")
		}
		var result PayableResult
		must(t, json.Unmarshal(turn("rep_ds", tool, map[string]string{"supplier": "S1", "due_through": args.DueThrough}, 200).Result, &result))
		if !reflect.DeepEqual(&result, r.Result) {
			t.Fatal("report mismatch")
		}
		turn("rep_ds", tool, map[string]string{"supplier": "S2", "due_through": args.DueThrough}, 400)
	}
	_, err = east.Exec(ctx, `INSERT INTO isolated.ebm_bill (bill_id,bill_type,eba_id,state,voucher_date,amount,finish_amount)
 SELECT n,'C','S1','A','20260130',100,0 FROM generate_series(4,103) n`)
	must(t, err)
	r = request(query(args.Supplier))
	if r.State != "ok" || r.Result == nil || len(r.Result.Rows) != 101 || r.Result.Totals["balance"] != "110.0000" || r.Result.Rows[100]["billId"] != "103" {
		t.Fatalf("incomplete pagination: %s", r.State)
	}
	if duringPage != nil {
		duringPage()
		return
	}
	_, err = east.Exec(ctx, `DELETE FROM isolated.mup_role_priv WHERE priv_obj_id='ebm_rep.pay'`)
	must(t, err)
	if CheckPayables(ctx, b) == nil {
		t.Fatal("non-export check accepted after revocation")
	}
	if r := request(query(args.Supplier)); r.State != "denied" || r.Result != nil {
		t.Fatalf("query after revocation: %s", r.State)
	}
}
