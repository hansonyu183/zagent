package oit

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/tests/oit"
)

type onlineOutput struct {
	State  string
	Tools  []string
	Result json.RawMessage
}

func onlinePipe(t *testing.T, cmd *exec.Cmd, login map[string]any, tools ...string) func(any) onlineOutput {
	t.Helper()
	cmd.Env = toolEnv()
	call := toolStream[onlineOutput](t, cmd)
	if r := call(login); r.State != "ok" || !slices.Equal(r.Tools, tools) {
		t.Fatalf("login %s tools %v", r.State, r.Tools)
	}
	return call
}

func TestOnlineDX(t *testing.T) {
	if os.Getenv("ZA43_DX") != "1" {
		t.Skip("isolated DX only")
	}
	ctx := context.Background()
	db := toolDB(t)
	s, err := New(ctx, db, oittest.Server, nil, nil)
	must(t, err)
	b := Binding{"buyer", Identity{"east", "finance"}}
	must(t, s.Reserve(ctx, b, User, true))
	login := browserLogin(t, browserModel(t), b.Ledger, b.Operator)
	must(t, s.Connect(ctx, b, login["data"].(map[string]any)["token"].(string)))
	cmd, _ := toolCommand(t, db, nil, "-online", b.Agent, b.Ledger, b.Operator, "ebm")
	const summary, bills = "ebm.pay.DX.parties", "ebm.pay.DX.bills"
	call := onlinePipe(t, cmd, login, summary, bills)
	east := database(t, "_east")
	q := map[string]any{}
	type row struct {
		PartyID, Balance string
		Count, BillID    int
	}
	var turn agentTurn
	if os.Getenv("ZA43_FREEHAND") != "" {
		_, turn = agentLogin(t, cmd.Path, b, login)
		if !slices.Equal(turn("ebm", "", nil, 200).Tools, []string{summary, bills}) {
			t.Fatal("DX catalog")
		}
	}
	type viewData struct {
		Through        string
		Parties, Bills json.RawMessage
	}
	var views []viewData
	mode := os.Getenv("ZA45_MODE")
	if mode != "" && turn == nil {
		t.Fatal("workbook requires Freehand")
	}
	for _, through := range []string{"", "20261216"} {
		report := viewData{Through: through}
		fields := map[string]string{}
		if through != "" {
			fields["through"] = through
		}
		q["arguments"] = fields
		params, err := json.Marshal(fields)
		must(t, err)
		// The workbook oracle already checks every SQL group and bill, including amounts.
		var expected map[string][]row
		if mode == "" {
			expected = map[string][]row{}
			oracle, err := east.Query(ctx, `WITH visible AS (
 SELECT eba_id,b.bill_id,amount-finish_amount-coalesce((
 SELECT sum(CASE bill_oper_type WHEN 'A' THEN amount ELSE -amount END)
 FROM isolated.ebm_io i WHERE i.bill_id=b.bill_id AND $1::text<>'' AND create_voucher_date>$1),0) bal
 FROM isolated.ebm_bill b WHERE 'B'=ANY(string_to_array(dept_id,',')) AND ($1='' OR voucher_date<=$1) AND bill_type='C')
 SELECT eba_id,coalesce(bill_id,0),count(*),round(sum(bal),2)::text FROM visible WHERE bal<>0
 GROUP BY GROUPING SETS ((eba_id),(eba_id,bill_id)) ORDER BY bill_id,eba_id`, through)
			must(t, err)
			for oracle.Next() {
				var x row
				must(t, oracle.Scan(&x.PartyID, &x.BillID, &x.Count, &x.Balance))
				if x.BillID == 0 {
					expected[summary] = append(expected[summary], x)
				} else {
					x.Count = 0
					expected[bills] = append(expected[bills], x)
				}
			}
			must(t, oracle.Err())
			if len(expected[summary]) != 3 || len(expected[bills]) != 29 {
				t.Fatal("fixture scope")
			}
		}
		for _, tool := range []string{summary, bills} {
			q["tool"] = tool
			var r onlineOutput
			if turn == nil {
				r = call(q)
			} else {
				r = turn("ebm", tool, fields, 200)
				if tool == summary {
					report.Parties = r.Result
				} else {
					report.Bills = r.Result
				}
			}
			if r.State != "ok" {
				t.Fatal(tool, r.State)
			}
			var rows []row
			must(t, json.Unmarshal(r.Result, &rows))
			view := strings.TrimPrefix(tool, "ebm.pay.DX.")
			var actual struct {
				Items []row
				Next  string
			}
			browserAPI(t, login, "ebm/ebm_rep.pay/books/"+view+"/read", `{"domain":"party-ledgers","view":"`+view+`","kind":"DX","limit":100,"fields":`+string(params)+"}", &actual)
			if actual.Next != "" || !slices.Equal(actual.Items, rows) || (expected != nil && !slices.Equal(rows, expected[tool])) {
				t.Fatal("DX API/SQL mismatch", tool, through)
			}
		}
		if mode != "" {
			views = append(views, report)
		}
	}
	if turn != nil {
		for _, tool := range []string{summary, bills} {
			var rows []row
			must(t, json.Unmarshal(turn("ebm", tool, map[string]string{"through": "20261216", "partyId": "S3"}, 200).Result, &rows))
			if tool == summary && (len(rows) != 1 || rows[0].Count != 2 || rows[0].Balance != "0.00") || tool == bills && (len(rows) != 2 || rows[0].BillID != 29 || rows[1].BillID != 30) {
				t.Fatal("Freehand DX")
			}
		}
		if mode != "" {
			c := oittest.LoginAs(t, b.Ledger, b.Operator)
			for _, v := range views {
				c.CheckOpenBills(v.Through, v.Bills)
			}
			data, err := json.Marshal(views)
			must(t, err)
			check := exec.Command("python3", "-I", "../../tests/oit/payables_xlsx.py", b.Ledger, "/api/v1/ebm/ebm_rep.pay/", t.TempDir(), mode)
			check.Env = []string{"PATH=" + os.Getenv("PATH"), "PGHOST=" + os.Getenv("PGHOST"), "PGDATABASE=" + os.Getenv("ZA39_DATABASE") + "_east"}
			check.Stdin = bytes.NewReader(data)
			check.Stdout, check.Stderr = os.Stdout, os.Stderr
			must(t, check.Run())
		}
	}
	_, err = east.Exec(ctx, "DELETE FROM isolated.mup_role_priv WHERE role_id='finance'")
	must(t, err)
	if r := call(q); r.State == "ok" || r.Result != nil {
		t.Fatal("revoked DX disclosed")
	}
}

// Read the real browser handler separately with an independent page size.
func browserAPI(t *testing.T, login map[string]any, path, body string, out any) {
	t.Helper()
	d := login["data"].(map[string]any)
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req, err := http.NewRequest(method, oittest.Server+"/api/v1/"+path, strings.NewReader(body))
	must(t, err)
	req.Header.Set("Authorization", "Bearer "+d["token"].(string))
	req.Header.Set("X-OIT-Model-Version", login["model"].(string))
	req.Header.Set("X-OIT-Ledger", d["ledger"].(map[string]any)["id"].(string))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", d["csrfToken"].(string))
	}
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal("independent API", res.StatusCode)
	}
	envelope := struct {
		Code *int
		Data any
	}{Data: out}
	must(t, json.NewDecoder(res.Body).Decode(&envelope))
	if envelope.Code == nil || *envelope.Code != 0 {
		t.Fatal("API code")
	}
}
