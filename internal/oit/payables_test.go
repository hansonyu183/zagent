package oit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestPayableScope(t *testing.T) {
	ctx := context.Background()
	s, err := NewToolService(ctx, database(t, ""), server, make([]byte, 32), callerKey)
	must(t, err)
	enroll := func(agent, op string, k Kind) Proof {
		b := Binding{agent, Identity{"east", op}}
		c := loginAs(t, "east", op)
		must(t, s.Reserve(ctx, b, k, true))
		must(t, s.Connect(ctx, b, c.token))
		return Proof{b, c.token}
	}
	monitor := enroll("watcher", "watch", Dedicated)
	recipient := enroll("clerk", "finance", User)
	check := func(m, r Proof, want error) {
		t.Helper()
		rows, err := s.PayableDetails(ctx, m, r, "20261217")
		if !errors.Is(err, want) {
			t.Fatalf("got %v want %v", err, want)
		}
		if want != nil {
			if len(rows) != 0 {
				t.Fatal("leaked rows")
			}
			return
		}
		if len(rows) != 1 || rows[0] != (Payable{26, "20261216", "37.25"}) {
			t.Fatal("incorrect overdue intersection")
		}
	}
	check(monitor, recipient, nil)
	check(recipient, monitor, ErrDenied)
	fake := monitor
	fake.Token = recipient.Token
	check(fake, recipient, ErrDenied)
	db := database(t, "_east")
	var amount string
	must(t, db.QueryRow(ctx, "SELECT (amount-finish_amount)::text FROM isolated.ebm_bill WHERE bill_id=26").Scan(&amount))
	var page struct {
		Items []struct {
			BillID  int64
			Balance string
		}
	}
	c := loginAs(t, "east", "finance")
	c.call("ebm/ebm_rep.pay/C/open?afterId=25", &bytes.Buffer{}, &page)
	if len(page.Items) != 4 || page.Items[0].BillID != 26 || page.Items[0].Balance != amount || amount != "37.25" {
		t.Fatal("API and SQL differ")
	}
	for _, role := range []string{"finance", "monitor"} {
		set := func(actions string) {
			_, err := db.Exec(ctx, "UPDATE isolated.mup_role_priv SET actions=$1 WHERE role_id=$2", actions, role)
			must(t, err)
		}
		set("")
		check(monitor, recipient, ErrDenied)
		set("A")
	}
	c = loginAs(t, "east", "watch")
	must(t, s.Authorize(ctx, monitor.Binding, c.token, c.csrf))
	_, token, err := s.access(ctx, Request{Agent: monitor.Agent}, monitor.Ledger, false)
	must(t, err)
	if !errors.Is(s.get(ctx, "east", token, "ebm/ebm_rep.pay/C/open", &page), ErrDenied) {
		t.Fatal("AB token used for payables")
	}
	tx, err := s.db.Begin(ctx)
	must(t, err)
	defer tx.Rollback(ctx)
	must(t, DisableIn(ctx, tx, monitor.Binding))
	must(t, tx.Commit(ctx))
	check(monitor, recipient, ErrDenied)
	status := func(want string) {
		state, err := s.GrantStatus(ctx, monitor.Binding)
		must(t, err)
		if state != want {
			t.Fatal("unexpected upstream state")
		}
	}
	bad, err := NewToolService(ctx, s.db, server, make([]byte, 32), strings.Repeat("ab", 32))
	must(t, err)
	if !errors.Is(bad.RevokeDisabled(ctx, "east"), ErrOffline) {
		t.Fatal("untrusted revocation accepted")
	}
	status("active")
	must(t, s.RevokeDisabled(ctx, "east"))
	status("revoked")
}

// Recheck #19 against the actual administrator directory. A change in
// published columns requires a new source review, not automatic activation.
func TestDirectoryFields(t *testing.T) {
	db := database(t, "_east")
	c := loginAs(t, "east", "directory")
	req, err := http.NewRequest(http.MethodGet, server+"/api/v1/mup/mup_user/users", nil)
	must(t, err)
	req.Header.Set("X-OIT-Model-Version", "oit-application-model-27")
	req.Header.Set("X-OIT-Ledger", c.ledger)
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("directory status %d", res.StatusCode)
	}
	var reply struct {
		Data struct{ Rows []map[string]*string }
	}
	must(t, json.NewDecoder(res.Body).Decode(&reply))
	var employee, unit string
	must(t, db.QueryRow(context.Background(), "SELECT emp_id,unit_id FROM isolated.mup_user WHERE user_id='finance'").Scan(&employee, &unit))
	for _, r := range reply.Data.Rows {
		if id := r["user_id"]; id != nil && *id == "finance" {
			if r["emp_id"] == nil || *r["emp_id"] != employee || r["unit_id"] == nil || *r["unit_id"] != unit {
				t.Fatal("unexpected directory mapping")
			}
			fields := slices.Sorted(maps.Keys(r))
			if strings.Join(fields, ",") != "ask_chg_pwd,can_chg_pwd,emp_id,frame_can_choose,frame_id,is_admin,note_info,state,unit_id,user_id,user_name" {
				t.Fatalf("review directory fields: %v", fields)
			}
			return
		}
	}
	t.Fatal("missing operator")
}
