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

func TestFreehandOnline(t *testing.T) {
	id, socket := os.Getenv("ZA43_FREEHAND"), os.Getenv("ZA43_LOGIN")
	if id == "" || socket == "" {
		t.Skip("run login_catalog.sh agent")
	}
	if !isolatedLogin(socket) {
		t.Fatal("not private fixture")
	}
	ctx := context.Background()
	db := toolDB(t)
	s, err := New(ctx, db, oittest.Server, nil, nil)
	must(t, err)
	b := Binding{"buyer", Identity{"east", "manager"}}
	must(t, s.Reserve(ctx, b, User, true))
	model := browserModel(t)
	first := oittest.BrowserLogin(t, model, b.Ledger, b.Operator)
	token := first["data"].(map[string]any)["token"].(string)
	must(t, s.Connect(ctx, b, token))
	cmd, _ := toolCommand(t, db, nil)
	signIn, turn := agentLogin(t, cmd.Path, b, first)
	const source = "sup.v_ab.source"
	catalog := turn("sup", "", nil, 200)
	if !slices.Contains(catalog.Tools, source) || slices.Contains(catalog.Tools, "sup.v_ab.by-number") {
		t.Fatal("wrong catalog", catalog.Tools)
	}
	turn("ebm", "", nil, 403)
	args := map[string]string{"number": "AA-1", "item": "2"}
	got := turn("sup", source, args, 200)
	var row map[string]any
	must(t, json.Unmarshal(got.Result, &row))
	req, err := http.NewRequest("GET", oittest.Server+"/api/v1/sup/v_ab/sources/AA-1/2", nil)
	must(t, err)
	req.Header.Set("X-OIT-Client", "service")
	req.Header.Set("X-OIT-Ledger", b.Ledger)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	defer res.Body.Close()
	var api map[string]any
	must(t, json.NewDecoder(res.Body).Decode(&api))
	sql := func(query string) string {
		out, err := exec.Command("mysql", "--no-defaults", "--socket="+socket, "-uroot", "-N", "isolated", "-e", query).Output()
		must(t, err)
		return strings.TrimSpace(string(out))
	}
	quantity := sql("SELECT std_num FROM ebs_vr_item WHERE voucher_id=2 AND item_id=2")
	if res.StatusCode != 200 || quantity != "5.0000" || row["remainingStandard"] != quantity || api["remainingStandard"] != quantity || row["number"] != "AA-1" || row["itemId"] != float64(2) {
		t.Fatal("source mismatch")
	}
	var available []sourceLine
	must(t, json.Unmarshal(turn("sup", "sup.v_ab.sources", nil, 200).Result, &available))
	if len(available) != 1 || available[0].Number != "AA-1" || available[0].ItemID != 2 || available[0].RemainingStandard != quantity {
		t.Fatal("source list scope")
	}
	var definition receiptDefinition
	must(t, json.Unmarshal(turn("sup", "sup.v_ab.definition", nil, 200).Result, &definition))
	if definition.Type != "AB" || definition.Numbering.Width == nil || *definition.Numbering.Width != 3 {
		t.Fatal("definition")
	}
	sql("DELETE FROM mup_role_priv WHERE role_id='orders' AND priv_obj_id='order_read'")
	turn("sup", source, args, 403)
	if signIn(oittest.BrowserLogin(t, model, b.Ledger, b.Operator)).State != "ok" {
		t.Fatal("re-login")
	}
	after := turn("sup", "", nil, 200)
	if slices.Contains(after.Tools, source) || slices.Contains(after.Tools, "sup.v_ab.sources") || !slices.Contains(after.Tools, "sup.v_ab.numbering") {
		t.Fatal("stale permissions", after.Tools)
	}
	preview := turn("sup", "sup.v_ab.numbering", map[string]string{"date": "20260102"}, 200)
	if !bytes.Contains(preview.Result, []byte("AB-20260102-001")) {
		t.Fatal("preview")
	}
	if signIn(oittest.BrowserLogin(t, model, b.Ledger, "worker")).State != "denied" {
		t.Fatal("foreign operator accepted")
	}
	turn("sup", "", nil, 503)
	t.Log("real Freehand: module catalog, source API/SQL, revocation, re-login and AB preview")
}

type agentTurn func(module, tool string, args map[string]string, want int, supplier ...string) onlineOutput

func agentLogin(t *testing.T, path string, b Binding, first map[string]any, env ...string) (func(any) onlineOutput, agentTurn) {
	t.Helper()
	cmd := exec.Command(path, "-freehand-online", b.Agent, b.Ledger, b.Operator)
	cmd.Env = append(toolEnv(), "ZAGENT_SOCKET="+os.Getenv("ZA43_SOCKET"))
	cmd.Env = append(cmd.Env, env...)
	signIn := oittest.ToolStream[onlineOutput](t, cmd)
	if signIn(first).State != "ok" {
		t.Fatal("initial sign-in")
	}
	mode := "first"
	turn := func(module, tool string, args map[string]string, want int, supplier ...string) onlineOutput {
		t.Helper()
		q := map[string]any{"ledger": b.Ledger, "module": module, "action": "catalog"}
		if tool != "" {
			q["action"] = "call"
			q["tool"] = tool
			q["arguments"] = args
		}
		if len(supplier) > 0 {
			q["supplier"] = supplier[0]
		}
		raw, err := json.Marshal(q)
		must(t, err)
		run := exec.Command("python3", "-B", "-m", "tests.oit.freehand", os.Getenv("ZA43_FREEHAND"), mode)
		mode = "online"
		run.Dir = "../.."
		run.Stdin = bytes.NewReader(raw)
		run.Stderr = os.Stderr
		payload, err := run.Output()
		must(t, err)
		var r struct {
			Code int
			Data onlineOutput
		}
		dec := json.NewDecoder(bytes.NewReader(payload))
		dec.DisallowUnknownFields()
		must(t, dec.Decode(&r))
		if r.Code != want || want != 200 && (len(r.Data.Result) > 0 || len(r.Data.Tools) > 0) {
			t.Fatalf("%s %s got %d %s", module, tool, r.Code, r.Data.State)
		}
		return r.Data
	}
	return signIn, turn
}
