package oit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

const server = "http://127.0.0.1:39319"

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func database(t *testing.T, suffix string) *pgxpool.Pool {
	t.Helper()
	name := os.Getenv("ZA39_DATABASE")
	if name == "" {
		t.Skip("run tests/oit/identity.sh")
	}
	ctx := context.Background()
	config, err := pgxpool.ParseConfig("dbname=" + name + suffix)
	must(t, err)
	if suffix == "" {
		config.ConnConfig.RuntimeParams["search_path"] = t.Name()
	}
	db, err := pgxpool.NewWithConfig(ctx, config)
	must(t, err)
	t.Cleanup(db.Close)
	if suffix == "" {
		_, err = db.Exec(ctx, "CREATE SCHEMA "+t.Name())
		must(t, err)
	}
	return db
}

// Separate acceptance client. Never pass login passwords to the binding service.
type acceptanceClient struct {
	t                   *testing.T
	ledger, token, csrf string
}

func (c acceptanceClient) call(path string, body *bytes.Buffer, out any) {
	t := c.t
	t.Helper()
	method := "GET"
	if body.Len() > 0 {
		method = "POST"
	}
	req, err := http.NewRequest(method, server+"/api/v1/"+path, body)
	must(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-OIT-Ledger", c.ledger)
	req.Header.Set("X-OIT-Client", "service")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("%s: HTTP %d", path, resp.StatusCode)
	}
	must(t, json.NewDecoder(resp.Body).Decode(out))
}

func loginAs(t *testing.T, ledger, operator string) acceptanceClient {
	t.Helper()
	c := acceptanceClient{t: t, ledger: ledger}
	var body bytes.Buffer
	must(t, json.NewEncoder(&body).Encode(map[string]string{"operator": operator, "password": "abc123"}))
	var login struct{ Token, CSRFToken string }
	c.call("_session/signin", &body, &login)
	c.token, c.csrf = login.Token, login.CSRFToken
	var who Identity
	c.call("_session", &bytes.Buffer{}, &who)
	if who != (Identity{ledger, operator}) {
		t.Fatal("unexpected operator")
	}
	return c
}

func checkReceipts(t *testing.T, s *Service, r Request, ledgers ...string) {
	t.Helper()
	ctx := context.Background()
	got, err := s.Receipts(ctx, r, "AB-1")
	must(t, err)
	if len(got) != len(ledgers) {
		t.Fatal("wrong count")
	}
	for i, l := range ledgers {
		verifyReceipt(t, got[i], l)
	}
}

func verifyReceipt(t *testing.T, got Receipt, l string) {
	t.Helper()
	ctx := context.Background()
	c := loginAs(t, l, "worker")
	var receipt struct{ NativeAmount string }
	c.call("sup/v_ab/by-number/AB-1", &bytes.Buffer{}, &receipt)
	var stored string
	must(t, database(t, "_"+l).QueryRow(ctx, "SELECT amount::text FROM isolated.ebs_vr WHERE voucher_id=1").Scan(&stored))
	if got.Source != (Identity{l, "worker"}) || got.Number != "AB-1" || got.NativeAmount != receipt.NativeAmount || receipt.NativeAmount != stored {
		t.Fatal("source mismatch")
	}
}

func TestSeparateOwners(t *testing.T) {
	ctx := context.Background()
	s, err := New(ctx, database(t, ""), server, nil, nil)
	must(t, err)
	sessions := map[string]string{}
	for ledger, agent := range map[string]string{"east": "alice", "west": "bob"} {
		id := Identity{ledger, "worker"}
		b := Binding{agent, id}
		must(t, s.Reserve(ctx, b, User, true))
		sessions[ledger] = loginAs(t, ledger, id.Operator).token
		must(t, s.Connect(ctx, b, sessions[ledger]))
	}
	r := Request{Agent: "alice", Sessions: sessions}
	checkReceipts(t, s, r, "east")
	r.Ledgers = []string{"west"}
	if rows, err := s.Receipts(ctx, r, "AB-1"); err == nil || len(rows) != 0 {
		t.Fatal("other owner's proof accepted")
	}
	r.Agent = "bob"
	checkReceipts(t, s, r, "west")
}

func TestBinding(t *testing.T) {
	ctx := context.Background()
	db := database(t, "")
	s, err := New(ctx, db, server, nil, nil)
	must(t, err)
	east := Binding{"alice", Identity{"east", "worker"}}
	west := Binding{"alice", Identity{"west", "worker"}}
	bot := Binding{"audit", Identity{"east", "manager"}}
	must(t, s.Reserve(ctx, east, User, true))
	must(t, s.Reserve(ctx, west, User, false))
	must(t, s.Reserve(ctx, bot, Dedicated, true))
	if !errors.Is(s.Reserve(ctx, Binding{"bob", bot.Identity}, User, true), ErrDenied) {
		t.Fatal("sync created user for dedicated operator")
	}
	et := loginAs(t, "east", "worker").token
	wt := loginAs(t, "west", "worker").token
	mt := loginAs(t, "east", "manager").token
	for _, token := range []string{"", wt, mt} {
		if s.Connect(ctx, east, token) == nil {
			t.Fatal("unverified binding")
		}
	}
	owner, err := s.Lookup(ctx, east.Identity)
	must(t, err)
	if owner.Bound {
		t.Fatal("failed verification activated reservation")
	}
	if s.Connect(ctx, bot, et) == nil {
		t.Fatal("borrowed operator")
	}
	must(t, s.Connect(ctx, bot, mt))
	owner, err = s.Lookup(ctx, bot.Identity)
	must(t, err)
	if !owner.Bound || owner.Kind != Dedicated || owner.Agent != "audit" {
		t.Fatal("dedicated ownership")
	}
	if s.Connect(ctx, Binding{"bob", east.Identity}, et) == nil {
		t.Fatal("unreserved agent")
	}
	must(t, s.Connect(ctx, east, et))
	must(t, s.Connect(ctx, west, wt))
	if !errors.Is(s.Authorize(ctx, east, et, "unused"), ErrOffline) {
		t.Fatal("upstream grant not available")
	}
	online := Request{Agent: "alice", Sessions: map[string]string{"east": et, "west": wt}}
	checkReceipts(t, s, online, "east")
	online.Current = "west"
	checkReceipts(t, s, online, "west")
	online.Ledgers = []string{"east", "west"}
	checkReceipts(t, s, online, "east", "west")
	denied := func(r Request) {
		t.Helper()
		if rows, err := s.Receipts(ctx, r, "AB-1"); err == nil || len(rows) != 0 {
			t.Fatal("unauthorized or partial disclosure")
		}
	}
	denied(Request{Agent: "alice"})
	denied(Request{Agent: "unbound", Current: "east", Sessions: online.Sessions})
	denied(Request{Agent: "alice", Current: "east", Ledgers: []string{"east", "missing"}, Sessions: online.Sessions})
	denied(Request{Agent: "audit", Sessions: map[string]string{"east": mt}})
	denied(Request{Agent: "alice", Current: "west", Sessions: map[string]string{"east": et, "west": et}})
	if source, err := s.Organization(ctx, online); err != nil || source != east.Identity {
		t.Fatal("organization did not use primary")
	}
	westDB := database(t, "_west")
	_, err = westDB.Exec(ctx, "UPDATE isolated.mup_role_priv SET actions=''")
	must(t, err)
	denied(online)
	checkReceipts(t, s, Request{Agent: "alice", Sessions: online.Sessions}, "east")
	_, err = westDB.Exec(ctx, "UPDATE isolated.mup_role_priv SET actions='A'")
	must(t, err)
	eastDB := database(t, "_east")
	_, err = eastDB.Exec(ctx, "UPDATE isolated.mup_user SET state='X' WHERE user_id='worker'")
	must(t, err)
	denied(online)
	if _, err = s.Organization(ctx, online); err == nil {
		t.Fatal("disabled primary")
	}
	_, err = eastDB.Exec(ctx, "UPDATE isolated.mup_user SET state='A' WHERE user_id='worker'")
	must(t, err)
	must(t, s.Stop(ctx, east, Disabled))
	if _, err = s.Organization(ctx, online); err == nil {
		t.Fatal("primary unavailable")
	}
	online.Ledgers = nil
	checkReceipts(t, s, online, "west")
	must(t, s.Stop(ctx, west, Unbound))
	denied(online)
	if s.Connect(ctx, west, wt) == nil {
		t.Fatal("stale session reactivated binding")
	}
}

func TestCredentialBoundary(t *testing.T) {
	for _, value := range []any{Request{Sessions: map[string]string{"east": "private-proof"}}, Access{Token: "private-proof"}} {
		encoded, err := json.Marshal(value)
		must(t, err)
		if bytes.Contains(encoded, []byte("private-proof")) {
			t.Fatal("proof serialized")
		}
	}
}
