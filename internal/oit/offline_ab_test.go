package oit

import (
	"context"
	"crypto/rand"
	"testing"

	"github.com/hansonyu183/zagent/tests/oit"
)

func TestCheckOfflineAB(t *testing.T) {
	ctx := context.Background()
	db := database(t, "")
	key := make([]byte, 32)
	_, err := rand.Read(key)
	must(t, err)
	s, err := NewToolService(ctx, db, oittest.Server, key, oittest.CallerKey)
	must(t, err)
	const agent = "ab-check"
	check := func(ledger, operator, number string, want ABDecision) {
		t.Helper()
		if got := s.CheckOfflineAB(ctx, agent, ledger, operator, number); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	east := Binding{agent, Identity{"east", "worker"}}
	west := Binding{agent, Identity{"west", "worker"}}
	for _, b := range []Binding{east, west} {
		c := oittest.LoginAs(t, b.Ledger, b.Operator)
		must(t, s.Reserve(ctx, b, User, b == east))
		must(t, s.Connect(ctx, b, c.Token))
		check(b.Ledger, b.Operator, "AB-1", ABUnverified)
		must(t, s.Authorize(ctx, b, c.Token, c.CSRF))
		check(b.Ledger, b.Operator, "AB-1", ABAllow)
	}
	if s.CheckOfflineAB(ctx, "", "west", "worker", "AB-1") != ABUnverified {
		t.Fatal("missing agent")
	}
	check("", "worker", "AB-1", ABUnverified)
	check("west", "", "AB-1", ABUnverified)
	check("west", "worker", "", ABUnverified)
	check("unknown", "worker", "AB-1", ABDeny)
	check("west", "manager", "AB-1", ABDeny)
	check("west", "worker", "AB-missing", ABUnverified)
	if s.CheckOfflineAB(ctx, "other", "west", "worker", "AB-1") != ABDeny {
		t.Fatal("another agent accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if s.CheckOfflineAB(cancelled, agent, "west", "worker", "AB-1") != ABUnverified {
		t.Fatal("cancelled check accepted")
	}

	ledger := database(t, "_west")
	if oittest.ReceiptAmount(t, "west", ledger) != "22.50" {
		t.Fatal("independent scope mismatch")
	}
	modify := func(sql string) { t.Helper(); _, err := ledger.Exec(ctx, sql); must(t, err) }
	modify("UPDATE isolated.mup_role_priv SET actions='' WHERE priv_obj_id='v_ab'")
	check("west", "worker", "AB-1", ABDeny)
	check("east", "worker", "AB-1", ABAllow)
	modify("UPDATE isolated.mup_role_priv SET actions='A' WHERE priv_obj_id='v_ab'")
	check("west", "worker", "AB-1", ABAllow)
	modify("INSERT INTO isolated.mup_user_limit VALUES (1,'worker','v_ab','visible_create_user_id')")
	if s.CheckOfflineAB(ctx, agent, "west", "worker", "AB-1") == ABAllow {
		t.Fatal("hidden receipt accepted")
	}
	modify("DELETE FROM isolated.mup_user_limit WHERE user_limit_id=1")
	check("west", "worker", "AB-1", ABAllow)

	oittest.Stop()
	check("west", "worker", "AB-1", ABUnverified)
	must(t, oittest.Start())
	check("west", "worker", "AB-1", ABAllow)
	oittest.RevokeAtIssuer(t, west.Ledger, agent, west.Operator)
	check("west", "worker", "AB-1", ABDeny)
	var active bool
	must(t, db.QueryRow(ctx, "SELECT state='active' AND sealed IS NOT NULL FROM oit_bindings WHERE agent=$1 AND ledger='west'", agent).Scan(&active))
	if !active {
		t.Fatal("check changed local binding")
	}
	check("east", "worker", "AB-1", ABAllow)
	must(t, s.Stop(ctx, east, Disabled))
	check("east", "worker", "AB-1", ABDeny)
}
