package oit

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Only the isolated harness supplies the temporary binary and four databases.
var upstream *exec.Cmd
var callerKey string
var audit bytes.Buffer

func startOIT() error {
	addr, err := net.Listen("tcp", "127.0.0.1:39319")
	if err != nil {
		return err
	}
	addr.Close()
	dir := os.Getenv("ZA39_BIN")
	upstream = exec.Command(dir+"/oit", "-config", dir+"/config")
	upstream.Env = append(os.Environ(), "OIT_AGENT_DSN=dbname="+os.Getenv("ZA39_DATABASE")+"_grants", "OIT_AGENT_KEY="+callerKey)
	upstream.Stderr = &audit
	if err := upstream.Start(); err != nil {
		return err
	}
	for n := 0; n < 100; n++ {
		resp, err := http.Get(server + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	stopOIT()
	return errors.New("oit-go startup failed")
}

func stopOIT() {
	if upstream != nil {
		upstream.Process.Signal(os.Interrupt)
		upstream.Wait()
		upstream = nil
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("ZA39_DATABASE") == "" {
		os.Exit(m.Run())
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(err)
	}
	callerKey = hex.EncodeToString(key)
	if err := startOIT(); err != nil {
		panic(err)
	}
	code := m.Run()
	stopOIT()
	if bytes.Contains(audit.Bytes(), []byte(callerKey)) {
		panic("caller key in audit")
	}
	os.Exit(code)
}

func TestLiveGrant(t *testing.T) {
	ctx := context.Background()
	if os.Getenv("ZA39_DATABASE") == "" {
		t.Skip("run tests/oit/identity.sh")
	}
	db, err := pgxpool.New(ctx, "dbname="+os.Getenv("ZA39_DATABASE"))
	must(t, err)
	t.Cleanup(db.Close)
	key := randomKey(t)
	restart := func() *Service {
		s, err := NewToolService(ctx, db, server, key, callerKey)
		must(t, err)
		return s
	}
	s := restart()
	east := Binding{"buyer", Identity{"east", "worker"}}
	west := Binding{"buyer", Identity{"west", "worker"}}
	request := Request{Agent: east.Agent, Ledgers: []string{"east", "west"}}
	enroll := func(b Binding) []byte {
		t.Helper()
		c := loginAs(t, b.Ledger, b.Operator)
		must(t, s.Reserve(ctx, b, User, b == east))
		must(t, s.Connect(ctx, b, c.token))
		if s.Authorize(ctx, b, c.token, "wrong") == nil {
			t.Fatal("wrong csrf accepted")
		}
		must(t, s.Authorize(ctx, b, c.token, c.csrf))
		if s.Authorize(ctx, b, c.token, "wrong") == nil {
			t.Fatal("reissue ignored csrf")
		}
		grant, err := s.grants.Issue(ctx, b, c.token, c.csrf)
		must(t, err)
		var sealed []byte
		must(t, db.QueryRow(ctx, "SELECT sealed FROM oit_bindings WHERE ledger=$1", b.Ledger).Scan(&sealed))
		raw, err := s.open(b, sealed)
		must(t, err)
		if !bytes.Equal(raw, grant) || bytes.Contains(sealed, grant) {
			t.Fatal("non-idempotent issue or plaintext storage")
		}
		return grant
	}
	eg, wg := enroll(east), enroll(west)
	probe := startTools(t, db, key)
	if _, err = s.grants.Exchange(ctx, east, wg); err == nil {
		t.Fatal("cross-ledger credential accepted")
	}
	checkReceipts(t, s, request, "east", "west")
	exchange := func(b Binding, grant []byte) Access {
		a, err := s.grants.Exchange(ctx, b, grant)
		must(t, err)
		return a
	}
	reject := func(b Binding, grant []byte, token string) {
		if _, err := s.grants.Exchange(ctx, b, grant); err == nil {
			t.Fatal("exchange still active")
		}
		if !errors.Is(s.verify(ctx, b.Identity, token), ErrDenied) {
			t.Fatal("old token not rejected")
		}
	}
	old := exchange(east, eg)
	stopOIT()
	must(t, startOIT())
	if !errors.Is(s.verify(ctx, east.Identity, old.Token), ErrDenied) {
		t.Fatal("restart retained prior token")
	}
	s = restart()
	checkReceipts(t, s, request, "east", "west")
	eastDB := database(t, "_east")
	modify := func(sql string) { _, err := eastDB.Exec(ctx, sql); must(t, err) }
	modify("UPDATE isolated.mup_user SET pwd='E39BDFA0858725FD28EE1216C4B83CCB' WHERE user_id='worker'")
	if rows, err := s.Receipts(ctx, request, "AB-1"); err != nil || len(rows) != 2 {
		t.Fatal("credential lost after password change")
	}
	modify("UPDATE isolated.mup_user SET pwd=(SELECT pwd FROM isolated.mup_user WHERE user_id='manager') WHERE user_id='worker'")
	old = exchange(east, eg)
	modify("UPDATE isolated.mup_role_priv SET actions=''")
	probe("east", "catalog", "denied")
	probe("east", "call", "denied")
	if exchange(east, eg).CanReadAB {
		t.Fatal("stale permissions")
	}
	if !errors.Is(s.get(ctx, "east", old.Token, "sup/v_ab/by-number/AB-1", &Receipt{}), ErrDenied) {
		t.Fatal("prior permission survived")
	}
	if rows, err := s.Receipts(ctx, request, "AB-1"); !errors.Is(err, ErrDenied) || len(rows) != 0 {
		t.Fatal("scope not enforced")
	}
	modify("UPDATE isolated.mup_role_priv SET actions='A'")
	probe("east", "catalog", "ok")
	checkReceipts(t, s, request, "east", "west")
	old = exchange(east, eg)
	modify("UPDATE isolated.mup_user SET state='X' WHERE user_id='worker'")
	reject(east, eg, old.Token)
	must(t, s.Stop(ctx, east, Disabled))
	modify("UPDATE isolated.mup_user SET state='A' WHERE user_id='worker'")
	reject(east, eg, old.Token)
	if _, err := s.Organization(ctx, request); err == nil {
		t.Fatal("disabled primary")
	}
	request.Ledgers = []string{"west"}
	checkReceipts(t, s, request, "west")
	probe("west", "call", "ok")
	old = exchange(west, wg)
	t.Log("Waiting for actual 60s token expiry")
	time.Sleep(61 * time.Second)
	if !errors.Is(s.verify(ctx, west.Identity, old.Token), ErrDenied) {
		t.Fatal("old token survived expiry")
	}
	checkReceipts(t, s, request, "west")
	old = exchange(west, wg)
	probe("west", "catalog", "ok")
	probe("west", "call", "ok")
	for _, step := range [][2]string{{"confirm", "confirm"}, {"deny", "denied"}, {"allow", "ok"}} {
		_, err = db.Exec(ctx, `UPDATE gov_templates SET rules=jsonb_build_object('tool:oit','allow','operation:oit:sup.v_ab.by-number',$1::text)`, step[0])
		must(t, err)
		probe("west", "call", step[1])
	}
	must(t, s.Stop(ctx, west, Unbound))
	probe("west", "call", "unavailable")
	reject(west, wg, old.Token)
	registry := database(t, "_grants")
	var revoked int
	must(t, registry.QueryRow(ctx, "SELECT count(*) FROM oit_agent.binding WHERE agent='buyer' AND revoked_at IS NOT NULL").Scan(&revoked))
	if revoked != 2 {
		t.Fatal("missing revoke records")
	}
	t.Log("real offline reads, scope change, expiry, restart and revocation verified")
}

func TestLiveIssueRollback(t *testing.T) {
	ctx := context.Background()
	db := database(t, "")
	s, err := NewToolService(ctx, db, server, make([]byte, 32), callerKey)
	must(t, err)
	b := Binding{"audit", Identity{"east", "manager"}}
	c := loginAs(t, b.Ledger, b.Operator)
	must(t, s.Reserve(ctx, b, User, true))
	must(t, s.Connect(ctx, b, c.token))
	_, err = db.Exec(ctx, "ALTER TABLE oit_bindings ADD CHECK(sealed IS NULL)")
	must(t, err)
	if s.Authorize(ctx, b, c.token, c.csrf) == nil {
		t.Fatal("expected failed local write")
	}
	check := func(want string) {
		state, err := s.GrantStatus(ctx, b)
		must(t, err)
		if state != want {
			t.Fatalf("got %s, want %s", state, want)
		}
	}
	check("active")
	must(t, s.Stop(ctx, b, Revoked))
	check("revoked")
	if _, err = s.grants.Issue(ctx, b, c.token, c.csrf); err == nil {
		t.Fatal("late issue after revoke")
	}
}
