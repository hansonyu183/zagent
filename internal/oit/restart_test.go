package oit_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Only the isolated tool process uses this loopback observer. Forward all
// requests unchanged. Keep one pre-restart short proof in memory for a
// negative probe. Never log credentials or retain exchange bodies and receipt data.
type trace struct {
	sync.Mutex
	old   string
	calls map[string][]string
}

func (a *trace) observe(res *http.Response) error {
	a.Lock()
	defer a.Unlock()
	r := res.Request
	ledger := r.Header.Get("X-OIT-Ledger")
	if a.calls == nil {
		if ledger == "east" && r.URL.Path == "/api/v1/_session" && res.StatusCode == 200 {
			a.old = r.Header.Get("Authorization")
		}
		return nil
	}
	path := r.URL.Path
	if res.StatusCode == 401 || res.StatusCode == 403 {
		path += " denied"
	}
	a.calls[ledger] = append(a.calls[ledger], path)
	return nil
}

func TestQueuedRestart(t *testing.T) {
	if os.Getenv("ZA53_RESTART") != "1" || os.Getenv("ZA39_DATABASE") == "" {
		t.Skip("isolated restart fixture only")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	revoke := os.Getenv("ZA53_REVOKE") == "west"
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Second)
	t.Cleanup(cancel)
	name := os.Getenv("ZA39_DATABASE")
	open := func(suffix string) *pgxpool.Pool {
		db, err := pgxpool.New(ctx, "dbname="+name+suffix)
		must(err)
		t.Cleanup(db.Close)
		return db
	}
	db := open("")
	_, err := db.Exec(ctx, governance.Schema+scheduler.Schema+`
 INSERT INTO gov_agents(id,department,enabled) VALUES('buyer','test',true);
 INSERT INTO gov_templates VALUES('read','{"tool:scheduler":"allow","tool:oit":"allow"}');
 INSERT INTO gov_assignments VALUES('agent:buyer','read');`)
	must(err)
	key := make([]byte, 32)
	_, err = rand.Read(key)
	must(err)
	ids, err := oit.NewToolService(ctx, db, oittest.Server, key, oittest.CallerKey)
	must(err)
	target, err := url.Parse(oittest.Server)
	must(err)
	var seen trace
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ModifyResponse = seen.observe
	proxy.Transport = &http.Transport{DisableKeepAlives: true}
	observer := httptest.NewServer(proxy)
	t.Cleanup(observer.Close)
	cmd := exec.CommandContext(ctx, os.Getenv("ZA39_BIN")+"/oit-tools", "buyer")
	cmd.Env = append(os.Environ(), "PGDATABASE="+name, "OIT_URL="+observer.URL, "OIT_AGENT_KEY="+oittest.CallerKey, "ZAGENT_OIT_SEAL_KEY="+hex.EncodeToString(key))
	tool := oittest.ToolStream[struct {
		State string
		Tools []string
		Rows  []oit.Receipt
	}](t, cmd)
	queue := func(q scheduler.Request) any {
		t.Helper()
		raw, err := json.Marshal(q)
		must(err)
		v := (scheduler.Queue{DB: db}).Handle(ctx, "buyer", q.Action == "tick", raw)
		if v.Code != 200 {
			t.Fatalf("%s returned %d", q.Action, v.Code)
		}
		return v.Data
	}
	const op = "sup.v_ab.by-number"
	beforeLogin := time.Now()
	ledgers := []string{"east", "west"}
	for _, ledger := range ledgers {
		b := oit.Binding{Agent: "buyer", Identity: oit.Identity{Ledger: ledger, Operator: "worker"}}
		c := oittest.LoginAs(t, ledger, b.Operator)
		must(ids.Reserve(ctx, b, oit.User, ledger == "east"))
		must(ids.Connect(ctx, b, c.Token))
		must(ids.Authorize(ctx, b, c.Token, c.CSRF))
		r := tool(map[string]string{"action": "catalog", "module": "sup", "ledger": ledger})
		if r.State != "ok" || !slices.Equal(r.Tools, []string{op}) {
			t.Fatal("missing original permission")
		}
		queue(scheduler.Request{Action: "plan", Plan: ledger, Task: "AB-1", Resource: "operation:oit:" + op})
	}
	queue(scheduler.Request{Action: "tick"})
	original := map[string]int64{}
	for _, ledger := range ledgers {
		var id int64
		must(db.QueryRow(ctx, "SELECT id FROM scheduler_batches WHERE plan=$1 AND state='queued' AND attempt=0", ledger).Scan(&id))
		original[ledger] = id
	}
	if revoke {
		oittest.RevokeAtIssuer(t, "west", "buyer", "worker")
	}
	oittest.Stop()
	seen.Lock()
	old := seen.old
	seen.calls = make(map[string][]string)
	seen.Unlock()
	if old == "" {
		t.Fatal("missing pre-restart proof")
	}

	// The fault controller restarts only oit-go. The polling consumer below
	// receives neither a readiness notification nor a new task.
	req, err := http.NewRequestWithContext(ctx, "GET", oittest.Server+"/api/v1/_session", nil)
	must(err)
	req.Header.Set("Authorization", old)
	req.Header.Set("X-OIT-Client", "service")
	req.Header.Set("X-OIT-Ledger", "east")
	var ready, probed time.Time
	var oldStatus int
	var startErr error
	restarted := make(chan struct{})
	go func() {
		defer close(restarted)
		watch, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		for {
			var n int
			startErr = db.QueryRow(watch, "SELECT count(*) FROM scheduler_batches WHERE state='queued' AND attempt=1 AND network_count=1").Scan(&n)
			if startErr != nil {
				return
			}
			if n == 2 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		startErr = oittest.Start()
		if startErr != nil {
			return
		}
		ready = time.Now()
		// Probe the old token while the consumer independently waits for
		// the retry lease. Its lifetime does not limit the recovery clock.
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			startErr = err
			return
		}
		probed = time.Now()
		oldStatus = res.StatusCode
		res.Body.Close()
	}()
	defer func() { <-restarted }()
	results := map[string][]oit.Receipt{}
	for len(results) < len(ledgers) {
		queue(scheduler.Request{Action: "tick"})
		item := queue(scheduler.Request{Action: "claim"})
		if item == nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		b := item.(scheduler.Batch)
		ledger := b.Plan
		if _, finished := results[ledger]; b.ID != original[ledger] || b.State != "running" || b.Task != "AB-1" || finished {
			t.Fatal("unexpected batch")
		}
		r := tool(map[string]string{"action": "call", "module": "sup", "ledger": ledger, "tool": op, "number": b.Task})
		report := scheduler.Request{ID: b.ID, Attempt: b.Attempt}
		if r.State != "ok" && (len(r.Rows) != 0 || len(r.Tools) != 0) {
			t.Fatal("data on failure")
		}
		switch r.State {
		case "unavailable":
			// Retry only an observed outage. An unavailable grant on a
			// healthy service is not permission to retry the business read.
			res, e := http.Get(oittest.Server + "/healthz")
			if e != nil {
				report.Action = "network"
			} else {
				res.Body.Close()
				report.Action = "wait"
				report.Progress = "authorization unavailable"
			}
		case "ok":
			if len(r.Rows) != 1 {
				t.Fatal("expected exactly one result")
			}
			report.Action = "done"
		default:
			t.Fatal("unexpected tool state", r.State)
		}
		queue(report)
		if report.Action == "network" {
			continue
		}
		results[ledger] = r.Rows
	}
	end := time.Now()
	<-restarted
	must(startErr)
	elapsed := end.Sub(ready)
	if elapsed < 0 || elapsed > 60*time.Second {
		t.Fatal("outside recovery window")
	}
	if probed.Sub(beforeLogin) >= time.Minute {
		t.Fatal("old proof could already have expired")
	}
	if oldStatus != 401 && oldStatus != 403 {
		t.Fatal("old proof survived")
	}
	grants := open("_grants")
	for _, ledger := range ledgers {
		amount := oittest.ReceiptAmount(t, ledger, open("_"+ledger))
		var revoked bool
		must(grants.QueryRow(ctx, "SELECT revoked_at IS NOT NULL FROM oit_agent.binding WHERE agent='buyer' AND ledger=$1 AND operator_id='worker'", ledger).Scan(&revoked))
		want := "done"
		paths := []string{"/api/v1/_agent/exchange", "/api/v1/_session", "/api/v1/sup/v_ab/by-number/AB-1"}
		if revoke && ledger == "west" {
			want = "waiting"
			paths = []string{"/api/v1/_agent/exchange denied"}
			if len(results[ledger]) != 0 || !revoked {
				t.Fatal("revocation ineffective")
			}
		} else if revoked || len(results[ledger]) != 1 || results[ledger][0] != (oit.Receipt{Source: oit.Identity{Ledger: ledger, Operator: "worker"}, Number: "AB-1", NativeAmount: amount}) {
			t.Fatal("wrong source or amount")
		}
		seen.Lock()
		calls := seen.calls[ledger]
		seen.Unlock()
		if !slices.Equal(calls, paths) {
			t.Fatalf("%s unexpected post-restart sequence %v", ledger, calls)
		}
		var ok bool
		must(db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM scheduler_batches b JOIN oit_bindings o USING(agent)
 WHERE b.id=$1 AND b.plan=$2 AND o.ledger=$2 AND o.state='active' AND b.state=$3 AND b.attempt=2 AND b.network_count=1)`, original[ledger], ledger, want).Scan(&ok))
		if !ok {
			t.Fatal("original attempt history or binding mismatch")
		}
		t.Logf("%s original batch %d %s, source API/SQL %s, calls %d", ledger, original[ledger], want, amount, len(calls))
	}
	queue(scheduler.Request{Action: "tick"})
	if queue(scheduler.Request{Action: "claim"}) != nil {
		t.Fatal("duplicate batch")
	}
	t.Logf("healthy to both committed outcomes %s; old proof HTTP %d", elapsed, oldStatus)
}
