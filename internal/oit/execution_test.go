package oit

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

const callAB = `{"action":"call","module":"sup","ledger":"west","tool":"sup.v_ab.by-number","number":"AB-1"}`

type abFixture struct {
	binding  Binding
	baseline Receipt
	env      []string
	stop     func()
	run      func(string, ...string) string
	start    func(string) string
	waiting  func(string) string
}

func newABFixture(t *testing.T, db *pgxpool.Pool) abFixture {
	t.Helper()
	ctx := context.Background()
	key := randomKey(t)
	s, err := NewToolService(ctx, db, oittest.Server, key, oittest.CallerKey)
	must(t, err)
	b := bindBuyer(t, ctx, s)
	t.Setenv("ZAGENT_CONFIRM_SOCKET", os.Getenv("ZA39_BIN")+"/confirm.sock")
	cmd, stop := toolCommand(t, db, key, b.Agent)
	_, err = db.Exec(ctx, `UPDATE gov_templates SET rules='{"tool:oit":"confirm","operation:oit:sup.v_ab.by-number":"confirm"}' WHERE name='reader'`)
	must(t, err)
	amount := oittest.ReceiptAmount(t, b.Ledger, database(t, "_"+b.Ledger))
	if amount != "22.50" {
		t.Fatal("unexpected AB baseline")
	}
	run := func(input string, args ...string) string {
		t.Helper()
		p := exec.Command(cmd.Path, args...)
		p.Env = cmd.Env
		p.Stdin = strings.NewReader(input)
		raw, err := p.Output()
		must(t, err)
		return strings.TrimSpace(string(raw))
	}
	start := func(want string) string {
		t.Helper()
		var receipt struct{ State, Key string }
		d := json.NewDecoder(strings.NewReader(run(callAB, "-begin", b.Agent)))
		d.DisallowUnknownFields()
		must(t, d.Decode(&receipt))
		if receipt.State != want || receipt.Key == "" {
			t.Fatal("no trusted receipt")
		}
		return receipt.Key
	}
	waiting := func(request string) string {
		t.Helper()
		var id string
		must(t, db.QueryRow(ctx, `SELECT m.id::text FROM oit_ab_requests r JOIN management_confirmations m USING(request_key)
 WHERE r.agent=$1 AND request_key=$2 AND r.confirmation_id=m.id AND m.state='waiting' AND decided_at IS NULL AND consumed_at IS NULL`, b.Agent, request).Scan(&id))
		return id
	}
	return abFixture{binding: b, baseline: Receipt{Source: b.Identity, Number: "AB-1", NativeAmount: amount},
		env: cmd.Env, stop: stop, run: run, start: start, waiting: waiting}
}

func TestABEmployeeDelivery(t *testing.T) {
	if os.Getenv("ZA46_EMPLOYEE_BIN") == "" {
		t.Skip("run tests/oit/employee.sh")
	}
	ctx := context.Background()
	db := toolDB(t)
	f := newABFixture(t, db)
	key := f.start("confirm")
	id := f.waiting(key)
	decide := exec.Command(os.Getenv("ZA39_BIN")+"/evidence", "-test.run=^TestABEmployeeEvidence$")
	decide.Env = append(f.env, "ZA43_EXECUTION="+key)
	decide.Stdout, decide.Stderr = os.Stdout, os.Stderr
	must(t, decide.Run())
	verify := func(state string) {
		t.Helper()
		must(t, db.QueryRow(ctx, `SELECT 1 FROM management_confirmations WHERE request_key=$1 AND id=$2
 AND state=$3 AND decided_at IS NOT NULL AND (consumed_at IS NOT NULL) = (state='consumed')`, key, id, state).Scan(nil))
	}
	verify("approved")
	var got toolReply
	must(t, json.Unmarshal([]byte(f.run("", "-deliver", f.binding.Agent, key)), &got))
	if got.State != "ok" || len(got.Rows) != 1 || got.Rows[0] != f.baseline {
		t.Fatal("delivery differs from independent AB baseline")
	}
	verify("consumed")
	if f.run("", "-deliver", f.binding.Agent, key) != `{"state":"unavailable"}` {
		t.Fatal("duplicate delivery")
	}
	t.Log("one execution and confirmation ID: waiting, signed approval, consumed once, replay withheld")
}

func TestABWaitRestart(t *testing.T) {
	if os.Getenv("ZA43_WAIT") != "1" {
		t.Skip("run tests/oit/identity.sh wait with #67")
	}
	ctx := context.Background()
	db := toolDB(t)
	f := newABFixture(t, db)
	f.stop()
	start, run, waiting := f.start, f.run, f.waiting
	b := f.binding
	first := start("confirm")
	id := waiting(first)
	if run("", "-resume", b.Agent, first) != `{"state":"unavailable"}` {
		t.Fatal("reconciled without management")
	}
	startManagement(t)
	if run("", "-deliver", b.Agent, first) != `{"state":"unavailable"}` || waiting(first) != id {
		t.Fatal("delivered without approval")
	}
	for _, invalid := range []string{strings.Replace(callAB, `"call"`, `"deliver"`, 1), strings.TrimSuffix(callAB, "}") + `,"confirmationId":"client"}`} {
		if run(invalid, b.Agent) != `{"state":"invalid"}` {
			t.Fatal("accepted host control from client")
		}
	}
	if run("", "-resume", b.Agent, first) != `{"state":"confirm"}` || waiting(first) != id {
		t.Fatal("lost original wait")
	}
	if second := start("confirm"); second == first || waiting(second) == id {
		t.Fatal("reused operation")
	}
	if run(callAB, b.Agent) != `{"state":"confirm"}` {
		t.Fatal("unexpected client response")
	}
	// Persist an execution whose initial source check cannot complete.
	// Once the source recovers, Reconcile must not turn it into a new wait.
	oittest.Stop()
	missing := start("unavailable")
	must(t, oittest.Start())
	if run("", "-resume", b.Agent, missing) != `{"state":"unavailable"}` || run("", "-deliver", b.Agent, missing) != `{"state":"unavailable"}` {
		t.Fatal("recreated missing wait")
	}
	var total int
	var missingRegistered bool
	must(t, db.QueryRow(ctx, `SELECT (SELECT count(*) FROM management_confirmations), m.id IS NOT NULL
 FROM oit_ab_requests r LEFT JOIN management_confirmations m USING(request_key) WHERE r.request_key=$1`, missing).Scan(&total, &missingRegistered))
	if total != 3 || missingRegistered {
		t.Fatal("unexpected registration count")
	}
	oittest.RevokeAtIssuer(t, b.Ledger, b.Agent, b.Operator)
	if run("", "-resume", b.Agent, first) != `{"state":"unavailable"}` || waiting(first) != id {
		t.Fatal("failed to pause after revocation")
	}
}
