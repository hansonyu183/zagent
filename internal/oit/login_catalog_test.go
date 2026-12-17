package oit

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/tests/oit"
)

// The trusted sign-in adapter alone sees the browser envelope and response header.
func browserLogin(t *testing.T, model, ledger, operator string) map[string]any {
	t.Helper()
	body, err := json.Marshal(map[string]string{"ledgerId": ledger, "identifier": operator, "password": "abc123"})
	must(t, err)
	req, err := http.NewRequest("POST", oittest.Server+"/api/v1/_session/signin", bytes.NewReader(body))
	must(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-OIT-Ledger", ledger)
	req.Header.Set("X-OIT-Model-Version", model)
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("browser login HTTP %d", res.StatusCode)
	}
	var envelope map[string]any
	must(t, json.NewDecoder(res.Body).Decode(&envelope))
	envelope["model"] = res.Header.Get("X-OIT-Model-Version")
	return envelope
}

func TestLoginCatalog(t *testing.T) {
	if os.Getenv("ZA43_LOGIN") == "" {
		t.Skip("isolated browser voucher fixture only")
	}
	ctx := context.Background()
	db, key := toolDB(t), randomKey(t)
	s, err := NewToolService(ctx, db, oittest.Server, key, oittest.CallerKey)
	must(t, err)
	b := Binding{"buyer", Identity{"za35", "reader"}}
	must(t, s.Reserve(ctx, b, User, true))
	model := browserModel(t)
	first := browserLogin(t, model, "za35", "reader")
	data := first["data"].(map[string]any)
	token := data["token"].(string)
	must(t, s.Connect(ctx, b, token))
	cmd, _ := toolCommand(t, db, key, "-login-catalog", "buyer", "za35", "sup")
	request := oittest.ToolStream[struct {
		State, Gap      string
		Tools, Unmapped []string
	}](t, cmd)
	check := func(login map[string]any, state, gap string, tools ...string) {
		t.Helper()
		got := request(login)
		if got.State != state || got.Gap != gap || !slices.Equal(got.Tools, tools) {
			t.Fatalf("unexpected login catalog state %s gap %s, tools %d", got.State, got.Gap, len(got.Tools))
		}
		if state != "ok" && len(got.Unmapped) != 0 {
			t.Fatal("login failure disclosed a catalog")
		}
		if state == "ok" && !slices.Equal(got.Unmapped, []string{"browser.sup.v_ab.by-number"}) {
			t.Fatal("missing online-only AB gaps")
		}
	}
	const list, detail = "sup.v_ab.list", "sup.v_ab.by-id"
	check(first, "ok", "", list, detail, "sup.v_ab.definition", "sup.v_ab.numbering")
	read := onlinePipe(t, exec.Command(cmd.Path, "-online", b.Agent, b.Ledger, b.Operator, "sup"), first, list, detail, "sup.v_ab.definition", "sup.v_ab.numbering")
	dates := map[string]string{"from": "20260201", "to": "20260203"}
	query := map[string]any{"tool": list, "arguments": dates}
	r := read(query)
	var rows []receiptRow
	must(t, json.Unmarshal(r.Result, &rows))
	var api struct{ Rows []receiptRow }
	browserAPI(t, first, "sup/v_ab?from=20260201&to=20260203&pageSize=100", "", &api)
	if !slices.Equal(rows, api.Rows) || len(rows) != 3 || rows[0].ID != "23" || rows[1].ID != "22" || rows[2].ID != "21" {
		t.Fatal("date scope")
	}
	query["supplier"] = "S1"
	r = read(query)
	if r.State != "ok" {
		t.Fatal("supplier details", r.State)
	}
	var found []receiptDetail
	must(t, json.Unmarshal(r.Result, &found))
	if len(found) != 2 || found[0].ID != "23" || found[1].ID != "21" {
		t.Fatal("supplier filter")
	}
	var lines []string
	for _, d := range found {
		for _, item := range d.Items {
			lines = append(lines, strings.Join([]string{d.ID, d.Supplier, *item["res_id"], *item["inp_num"], *item["std_num"], *item["tax_amount"]}, ":"))
		}
	}
	sql := exec.Command("mysql", "--no-defaults", "--socket="+os.Getenv("ZA43_LOGIN"), "-uprobe", "-N", "za35", "-e", `SELECT CONCAT_WS(':',v.voucher_id,r.eba_id,i.res_id,i.inp_num,i.std_num,i.tax_amount)
 FROM ebs_v v JOIN ebs_vr r USING(voucher_id) JOIN ebs_vr_item i USING(voucher_id)
 WHERE voucher_type='AB' AND create_user_id='reader' AND voucher_date BETWEEN '20260201' AND '20260203' AND r.eba_type='B' AND r.eba_id='S1'
 ORDER BY v.voucher_id DESC,i.item_id`)
	sql.Env = append(os.Environ(), "MYSQL_PWD=localonly")
	raw, err := sql.Output()
	must(t, err)
	if strings.TrimSpace(string(raw)) != strings.Join(lines, "\n") {
		t.Fatal("SQL", string(raw), lines)
	}
	byID := map[string]any{"tool": detail, "arguments": map[string]string{"id": "21"}}
	var one receiptDetail
	must(t, json.Unmarshal(read(byID).Result, &one))
	if one.ID != "21" || *one.Items[0]["ref_voucher_no"] != "AA-91" {
		t.Fatal("AB source")
	}

	if os.Getenv("ZA43_FREEHAND") != "" {
		_, turn := agentLogin(t, cmd.Path, b, first)
		var listRows []receiptRow
		must(t, json.Unmarshal(turn("sup", list, dates, 200).Result, &listRows))
		if !slices.Equal(listRows, api.Rows) {
			t.Fatal("Freehand list")
		}
		var detailRow receiptDetail
		must(t, json.Unmarshal(turn("sup", detail, map[string]string{"id": "21"}, 200).Result, &detailRow))
		if !reflect.DeepEqual(detailRow, one) {
			t.Fatal("Freehand detail")
		}
		result := turn("sup", list, dates, 200, "S1")
		oracle := exec.Command("python3", "-B", "-m", "unittest", "-v", "test_receipt.Receipt.test_browser_receipts")
		oracle.Dir = "../../tests/oit"
		oracle.Env = append(os.Environ(), "ZA45_BROWSER_PORT="+os.Getenv("ZA39_PORT"), "ZA35_PASSWORD=abc123")
		oracle.Stdin = bytes.NewReader(result.Result)
		oracle.Stdout, oracle.Stderr = os.Stdout, os.Stderr
		must(t, oracle.Run())
	}
	must(t, s.Authorize(ctx, b, token, data["csrfToken"].(string)))
	check(first, "ok", "", list, detail, "sup.v_ab.definition", "sup.v_ab.numbering", "sup.v_ab.by-number")
	other := browserLogin(t, model, "za35", "denied")
	check(other, "denied", "identity")
	data["token"] = other["data"].(map[string]any)["token"]
	check(first, "denied", "identity")
	data["token"] = token
	first["model"] = "stale"
	check(first, "unavailable", "model")
	first["model"] = model
	data["routes"] = map[string]string{"voucher:AB": "sup/other"}
	check(first, "denied", "route")
	changed := browserLogin(t, model, "za35", "reader")
	changed["data"].(map[string]any)["permissions"] = map[string]any{"administrator": true}
	check(changed, "denied", "permissions")
	again := browserLogin(t, model, "za35", "reader")
	check(again, "ok", "", list, detail, "sup.v_ab.definition", "sup.v_ab.numbering", "sup.v_ab.by-number")
	// Only narrow the private sample provisioned by login_catalog.sh.
	socket := os.Getenv("ZA43_LOGIN")
	if !isolatedLogin(socket) {
		t.Fatal("not the login fixture")
	}
	must(t, exec.Command("mysql", "--no-defaults", "--socket="+socket, "-uroot", "za35", "-e",
		"DELETE FROM mup_role_priv WHERE role_id='buyer' AND priv_obj_id='v_ab' AND actions='A'").Run())
	if r := read(byID); r.State == "ok" || r.Result != nil {
		t.Fatal("revoked AB disclosed")
	}
	fresh := browserLogin(t, model, "za35", "reader")
	resources := fresh["data"].(map[string]any)["permissions"].(map[string]any)["resources"].(map[string]any)
	if _, ok := resources["voucher-type-AB"]; ok {
		t.Fatal("reader retained AB after re-login")
	}
	check(fresh, "denied", "projection")
}

func isolatedLogin(socket string) bool {
	dir := filepath.Dir(socket)
	return dir == os.Getenv("PGHOST") && filepath.Dir(dir) == filepath.Clean(os.TempDir()) && strings.HasPrefix(filepath.Base(dir), "za43-login.") && filepath.Base(socket) == "mysql.sock"
}
