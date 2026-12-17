package oit

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/tests/oit"
)

func TestABWaitRestart(t *testing.T) {
	if os.Getenv("ZA43_WAIT") != "1" {
		t.Skip("run tests/oit/identity.sh wait with #67")
	}
	ctx := context.Background()
	db := toolDB(t)
	key := randomKey(t)
	s, err := NewToolService(ctx, db, oittest.Server, key, oittest.CallerKey)
	must(t, err)
	b := bindBuyer(t, ctx, s)
	cmd, stop := toolCommand(t, db, key, b.Agent)
	stop()
	_, err = db.Exec(ctx, `UPDATE gov_templates SET rules='{"tool:oit":"confirm","operation:oit:sup.v_ab.by-number":"confirm"}' WHERE name='reader'`)
	must(t, err)
	if oittest.ReceiptAmount(t, b.Ledger, database(t, "_west")) != "22.50" {
		t.Fatal("unexpected AB baseline")
	}
	const call = `{"action":"call","module":"sup","ledger":"west","tool":"sup.v_ab.by-number","number":"AB-1"}`
	run := func(input string, args ...string) string {
		t.Helper()
		p := exec.Command(cmd.Path, args...)
		p.Env = cmd.Env
		p.Stdin = strings.NewReader(input)
		raw, err := p.Output()
		must(t, err)
		return strings.TrimSpace(string(raw))
	}
	start := func() string {
		t.Helper()
		var receipt struct{ State, Key string }
		d := json.NewDecoder(strings.NewReader(run(call, "-begin", b.Agent)))
		d.DisallowUnknownFields()
		must(t, d.Decode(&receipt))
		if receipt.State != "confirm" || receipt.Key == "" {
			t.Fatal("no trusted receipt")
		}
		return receipt.Key
	}
	waiting := func(request string) string {
		t.Helper()
		var id string
		must(t, db.QueryRow(ctx, `SELECT m.id::text FROM oit_ab_requests r JOIN management_confirmations m USING(request_key)
 WHERE r.agent=$1 AND request_key=$2 AND m.state='waiting' AND decided_at IS NULL AND consumed_at IS NULL`, b.Agent, request).Scan(&id))
		return id
	}
	first := start()
	id := waiting(first)
	if run("", "-resume", b.Agent, first) != `{"state":"confirm"}` || waiting(first) != id {
		t.Fatal("lost original wait")
	}
	if second := start(); second == first || waiting(second) == id {
		t.Fatal("reused operation")
	}
	if run(call, b.Agent) != `{"state":"confirm"}` {
		t.Fatal("unexpected client response")
	}
	oittest.RevokeAtIssuer(t, b.Ledger, b.Agent, b.Operator)
	if run("", "-resume", b.Agent, first) != `{"state":"unavailable"}` || waiting(first) != id {
		t.Fatal("failed to pause after revocation")
	}
}
