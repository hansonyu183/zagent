package oit

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"testing"
)

// Only the issuer is simulated. No production provider exists in oit-go yet.
type trialIssuer struct {
	token               string
	allowed, failRevoke bool
	exchanges           int
	revoked             Binding
	duringExchange      func()
}

func (*trialIssuer) Issue(context.Context, Binding, string) ([]byte, error) {
	return []byte("synthetic-grant"), nil
}

func (g *trialIssuer) Exchange(_ context.Context, _ Binding, grant []byte) (Access, error) {
	if string(grant) != "synthetic-grant" {
		return Access{}, ErrDenied
	}
	g.exchanges++
	if g.duringExchange != nil {
		g.duringExchange()
	}
	return Access{g.token, g.allowed}, nil
}

func (g *trialIssuer) Revoke(_ context.Context, b Binding) error {
	g.revoked = b
	if g.failRevoke {
		return ErrUnavailable
	}
	return nil
}

func TestSimulatedIssuer(t *testing.T) {
	ctx := context.Background()
	db := database(t, "")
	key := make([]byte, 32)
	_, err := rand.Read(key)
	must(t, err)
	token := loginAs(t, "east", "worker").token
	issuer := &trialIssuer{token: token, allowed: true}
	start := func() *Service {
		s, err := New(ctx, db, server, key, issuer)
		must(t, err)
		return s
	}
	s := start()
	b := Binding{"alice", Identity{"east", "worker"}}
	must(t, s.Reserve(ctx, b, User, true))
	must(t, s.Connect(ctx, b, token))
	must(t, s.Authorize(ctx, b, token))
	var sealed []byte
	must(t, db.QueryRow(ctx, "SELECT sealed FROM oit_bindings WHERE agent='alice'").Scan(&sealed))
	if len(sealed) == 0 || bytes.Contains(sealed, []byte("synthetic-grant")) || bytes.Contains(sealed, []byte(token)) {
		t.Fatal("credential storage")
	}
	for _, other := range []Binding{{"someone", b.Identity}, {"alice", Identity{"west", "worker"}}, {"alice", Identity{"east", "manager"}}} {
		if _, err := s.open(other, sealed); err == nil {
			t.Fatal("ciphertext substitution")
		}
	}
	r := Request{Agent: b.Agent}
	read := func(ok bool) {
		t.Helper()
		rows, err := s.Receipts(ctx, r, "AB-1")
		if ok && (err != nil || len(rows) != 1 || rows[0].NativeAmount != "11.25") || !ok && (err == nil || len(rows) != 0) {
			t.Fatalf("unexpected read result: %v", err)
		}
	}
	read(true)
	s = start()
	issuer.token = "expired"
	read(false)
	issuer.token = token
	issuer.allowed = false
	read(false)
	issuer.allowed = true
	east := database(t, "_east")
	_, err = east.Exec(ctx, "UPDATE isolated.mup_user SET pwd=NULL WHERE user_id='worker'")
	must(t, err)
	read(true)
	_, err = east.Exec(ctx, "UPDATE isolated.mup_user SET pwd=(SELECT pwd FROM isolated.mup_user WHERE user_id='manager') WHERE user_id='worker'")
	must(t, err)
	if issuer.exchanges != 4 {
		t.Fatal("cached authorization")
	}
	issuer.failRevoke = true
	issuer.duringExchange = func() {
		if !errors.Is(s.Stop(ctx, b, Revoked), ErrOffline) {
			t.Fatal("missing pending revoke")
		}
	}
	read(false)
	issuer.duringExchange = nil
	s = start()
	read(false)
	issuer.failRevoke = false
	issuer.revoked = Binding{}
	must(t, s.Stop(ctx, b, Revoked))
	must(t, db.QueryRow(ctx, "SELECT sealed FROM oit_bindings WHERE agent='alice'").Scan(&sealed))
	if sealed != nil || issuer.revoked != b {
		t.Fatal("revocation retry incomplete")
	}
}

func TestSimulatedIssueRollback(t *testing.T) {
	ctx := context.Background()
	db := database(t, "")
	issuer := &trialIssuer{}
	s, err := New(ctx, db, server, make([]byte, 32), issuer)
	must(t, err)
	b := Binding{"alice", Identity{"east", "worker"}}
	token := loginAs(t, "east", "worker").token
	must(t, s.Reserve(ctx, b, User, true))
	must(t, s.Connect(ctx, b, token))
	_, err = db.Exec(ctx, "ALTER TABLE oit_bindings ADD CHECK(sealed IS NULL)")
	must(t, err)
	if s.Authorize(ctx, b, token) == nil {
		t.Fatal("expected failed local write")
	}
	must(t, s.Stop(ctx, b, Revoked))
	if issuer.revoked != b {
		t.Fatal("orphaned upstream grant")
	}
}
