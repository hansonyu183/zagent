package oit

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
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
	request := toolStream[struct {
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
		if state == "ok" && (!slices.Contains(got.Unmapped, "browser.sup.v_ab.list") || !slices.Contains(got.Unmapped, "browser.sup.v_ab.by-id")) {
			t.Fatal("missing online-only AB gaps")
		}
	}
	check(first, "unavailable", "grant")
	must(t, s.Authorize(ctx, b, token, data["csrfToken"].(string)))
	check(first, "ok", "", "sup.v_ab.by-number")
	other := browserLogin(t, model, "za35", "denied")
	check(other, "denied", "projection")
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
	check(again, "ok", "", "sup.v_ab.by-number")
	// Only narrow the private sample provisioned by login_catalog.sh.
	socket := os.Getenv("ZA43_LOGIN")
	if !strings.HasPrefix(socket, "/tmp/za43-login.") || filepath.Dir(socket) != os.Getenv("PGHOST") {
		t.Fatal("not the login fixture")
	}
	must(t, exec.Command("mysql", "--no-defaults", "--socket="+socket, "-uroot", "za35", "-e",
		"DELETE FROM mup_role_priv WHERE role_id='buyer' AND priv_obj_id='v_ab' AND actions='A'").Run())
	check(again, "denied", "grant")
	fresh := browserLogin(t, model, "za35", "reader")
	resources := fresh["data"].(map[string]any)["permissions"].(map[string]any)["resources"].(map[string]any)
	if _, ok := resources["voucher-type-AB"]; ok {
		t.Fatal("reader retained AB after re-login")
	}
	check(fresh, "denied", "projection")
}
