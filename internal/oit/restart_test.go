//go:build collaboration

package oit_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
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

func (a *trace) listen(t *testing.T) string {
	target, err := url.Parse(oittest.Server)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ModifyResponse = a.observe
	proxy.Transport = &http.Transport{DisableKeepAlives: true}
	observer := httptest.NewServer(proxy)
	t.Cleanup(observer.Close)
	return observer.URL
}

func TestQueuedRestart(t *testing.T) { queuedRestart(t, nil) }

type restartTool func(context.Context, string, string) *exec.Cmd
type resumeBatch func(scheduler.Batch, scheduler.TimeClaim) scheduler.Request

func queuedRestart(t *testing.T, setup func(context.Context, scheduler.Queue, *oit.Service, restartTool) (resumeBatch, func(string, string))) {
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
	_, err := db.Exec(ctx, governance.Schema+scheduler.Schema+collaboration.Schema+scheduler.TaskSchema+`
 INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES('buyer','test','east','worker',true);
 INSERT INTO gov_templates VALUES('read','{"tool:scheduler":"allow","tool:oit":"allow"}');
 INSERT INTO gov_assignments VALUES('agent:buyer','read');`)
	must(err)
	key := make([]byte, 32)
	_, err = rand.Read(key)
	must(err)
	ids, err := oit.NewToolService(ctx, db, oittest.Server, key, oittest.CallerKey)
	must(err)
	var seen trace
	observer := seen.listen(t)
	command := func(ctx context.Context, arg, endpoint string) *exec.Cmd {
		if endpoint == "" {
			endpoint = observer
		}
		cmd := exec.CommandContext(ctx, os.Getenv("ZA39_BIN")+"/oit-tools", arg)
		cmd.Env = append(os.Environ(), "PGDATABASE="+name, "OIT_URL="+endpoint, "OIT_AGENT_KEY="+oittest.CallerKey, "ZAGENT_OIT_SEAL_KEY="+hex.EncodeToString(key))
		return cmd
	}
	tool := oittest.ToolStream[struct {
		State string
		Tools []string
		Rows  []oit.Receipt
	}](t, command(ctx, "buyer", observer))
	tasks := scheduler.Queue{DB: db, RegisterTime: func(ctx context.Context, tx pgx.Tx, agent, plan, occurrence string) (string, error) {
		task, err := collaboration.RegisterTask(ctx, tx, collaboration.BatchRef{Agent: agent, Plan: plan, Occurrence: occurrence})
		return task.ID, err
	}}
	send := func(q scheduler.Request) scheduler.Reply {
		t.Helper()
		raw, err := json.Marshal(q)
		must(err)
		return tasks.Handle(ctx, "buyer", q.Action == "tick", raw)
	}
	queue := func(q scheduler.Request) any {
		t.Helper()
		v := send(q)
		if v.Code != 200 {
			t.Fatalf("%s returned %d", q.Action, v.Code)
		}
		return v.Data
	}
	const op = "sup.v_ab.by-number"
	const resource = "operation:oit:" + op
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
		must(tasks.PlanTask(ctx, b.Agent, scheduler.Request{Plan: ledger, Task: "read receipt", Resource: resource},
			scheduler.TimeTarget{Ledger: ledger, Operator: b.Operator, Number: "AB-1"}))
	}
	var resume resumeBatch
	var verify func(string, string)
	if setup != nil {
		resume, verify = setup(ctx, tasks, ids, command)
	}
	var change *personnelChange
	if kind := os.Getenv("ZA53_CHANGE"); kind != "" {
		if revoke {
			t.Fatal("run personnel and issuer cases separately")
		}
		change = personnelFixture(t, ctx, db, ids, kind, open)
		t.Log("queued personnel case", kind)
	}
	departed := change != nil && change.kind == "departure"
	queue(scheduler.Request{Action: "tick"})
	type link struct {
		id               int64
		task, occurrence string
	}
	original := map[string]link{}
	for _, ledger := range ledgers {
		var l link
		must(db.QueryRow(ctx, `SELECT b.id,t.id::text,b.occurrence FROM scheduler_batches b
 JOIN collaboration_tasks t USING(agent,plan,occurrence)
 WHERE b.agent='buyer' AND b.plan=$1 AND b.state='queued' AND b.attempt=0
 AND b.collaboration_id=t.id AND b.id=t.batch_id`, ledger).Scan(&l.id, &l.task, &l.occurrence))
		original[ledger] = l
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
		if change != nil {
			startErr = change.apply(ctx, db)
			if startErr != nil {
				return
			}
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
		if change != nil && change.disabled != "" {
			startErr = ids.RevokeDisabled(ctx, change.disabled)
		}
	}()
	defer func() { <-restarted }()
	results := map[string][]oit.Receipt{}
	for len(results) < len(ledgers) {
		queue(scheduler.Request{Action: "tick"})
		item := send(scheduler.Request{Action: "claim"})
		if item.Code == 403 {
			break
		}
		if item.Code != 200 {
			t.Fatalf("claim status %d", item.Code)
		}
		if item.Data == nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		b := item.Data.(scheduler.Batch)
		// Recheck the original coordinates before passing the claim to either path.
		claim, err := tasks.TimeClaim(ctx, "buyer", b.ID, b.Attempt)
		must(err)
		ledger := b.Plan
		l := original[ledger]
		if _, finished := results[ledger]; finished || b.ID != l.id || claim.TaskID != l.task || claim.Occurrence != l.occurrence ||
			claim.Plan != ledger || claim.Resource != resource ||
			claim.Target != (scheduler.TimeTarget{Ledger: ledger, Operator: "worker", Number: "AB-1"}) {
			t.Fatal("unexpected task, target or submission state")
		}
		if resume != nil && b.Attempt > 1 {
			report := resume(b, claim)
			queue(report)
			if report.Action != "unknown" {
				results[ledger] = nil
			}
			continue
		}
		if claim.State != "running" || claim.Reference != "" {
			t.Fatal("read after submit")
		}
		r := tool(map[string]string{"action": "call", "module": "sup", "ledger": claim.Target.Ledger, "tool": op, "number": claim.Target.Number})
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
	if departed {
		// Check again when both retries are due, not only during backoff.
		var retryAt time.Time
		must(db.QueryRow(ctx, "SELECT max(available) FROM scheduler_batches WHERE agent='buyer'").Scan(&retryAt))
		time.Sleep(time.Until(retryAt))
		if len(results) != 0 || send(scheduler.Request{Action: "claim"}).Code != 403 {
			t.Fatal("departed agent admitted")
		}
		// The pre-existing private tool process must also refuse the secondary
		// credential even though that grant is still active at the issuer.
		for _, ledger := range ledgers {
			r := tool(map[string]string{"action": "call", "module": "sup", "ledger": ledger, "tool": op, "number": "AB-1"})
			if r.State != "denied" || len(r.Rows)+len(r.Tools) != 0 {
				t.Fatal("departed agent received tool data")
			}
		}
	} else {
		elapsed := end.Sub(ready)
		if len(results) != len(ledgers) || elapsed < 0 || elapsed > 60*time.Second {
			t.Fatal("incomplete or outside recovery window")
		}
		t.Logf("healthy to both committed outcomes %s", elapsed)
	}
	if probed.Sub(beforeLogin) >= time.Minute {
		t.Fatal("old proof could already have expired")
	}
	if oldStatus != 401 && oldStatus != 403 {
		t.Fatal("old proof survived")
	}
	var checkpoint, delivered string
	grants := open("_grants")
	for _, ledger := range ledgers {
		disabled := change != nil && change.disabled == ledger
		issuerOnly := revoke && ledger == "west"
		var revoked bool
		must(grants.QueryRow(ctx, "SELECT revoked_at IS NOT NULL FROM oit_agent.binding WHERE agent='buyer' AND ledger=$1 AND operator_id='worker'", ledger).Scan(&revoked))
		want := "done"
		paths := []string{"/api/v1/_agent/exchange", "/api/v1/_session", "/api/v1/sup/v_ab/by-number/AB-1"}
		state, attempt := "active", 2
		if disabled {
			state = "disabled"
		}
		if revoked != (disabled || issuerOnly) {
			t.Fatal("issuer state mismatch")
		}
		switch {
		case departed:
			want, attempt, paths = "queued", 1, nil
		case disabled:
			want, paths = "waiting", nil
		case issuerOnly:
			want, paths = "waiting", []string{"/api/v1/_agent/exchange denied"}
		}
		if want == "done" || issuerOnly {
			amount := oittest.ReceiptAmount(t, ledger, open("_"+ledger))
			if resume != nil && !issuerOnly {
				delivered = amount
			}
			if resume == nil && want == "done" && (len(results[ledger]) != 1 || results[ledger][0] != (oit.Receipt{Source: oit.Identity{Ledger: ledger, Operator: "worker"}, Number: "AB-1", NativeAmount: amount})) {
				t.Fatal("wrong source or amount")
			}
			t.Logf("%s independent API/SQL %s", ledger, amount)
		}
		if want != "done" && len(results[ledger]) != 0 {
			t.Fatal("unexpected receipt")
		}
		seen.Lock()
		calls := seen.calls[ledger]
		seen.Unlock()
		if !slices.Equal(calls, paths) {
			t.Fatalf("%s unexpected post-restart sequence %v", ledger, calls)
		}
		ref, evidence := "", ""
		l := original[ledger]
		if resume != nil {
			attempt = 3
			ref = fmt.Sprintf("ab:%s:%d", l.task, l.id)
			if issuerOnly {
				want, evidence = "held", "no terminal receipt"
			} else {
				checkpoint, evidence = ref, ref
			}
		}
		var ok bool
		must(db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM scheduler_batches b JOIN oit_bindings o USING(agent)
 JOIN collaboration_tasks t ON b.collaboration_id=t.id AND b.id=t.batch_id
 WHERE b.id=$1 AND b.plan=$2 AND t.id::text=$7 AND b.occurrence=$8 AND o.ledger=$2 AND o.state=$4 AND b.state=$3 AND b.attempt=$5 AND b.network_count=1
 AND (o.sealed IS NULL)=$6 AND o.grant_requested<>$6 AND b.evidence=$9 AND b.operation_ref=$10
 AND b.progress=CASE WHEN b.state='waiting' THEN 'authorization unavailable' ELSE '' END
 AND (b.state<>'queued' OR b.available<=clock_timestamp()))`, l.id, ledger, want, state, attempt, disabled, l.task, l.occurrence, evidence, ref).Scan(&ok))
		if !ok {
			t.Fatal("original attempt history or binding mismatch")
		}
		t.Logf("%s original batch %d UUID retained, %s, binding %s, revoked %t, calls %d", ledger, l.id, want, state, revoked, len(calls))
	}
	if verify != nil {
		verify(checkpoint, delivered)
	}
	if !departed {
		queue(scheduler.Request{Action: "tick"})
		if queue(scheduler.Request{Action: "claim"}) != nil {
			t.Fatal("duplicate batch")
		}
	}
	t.Logf("old proof HTTP %d", oldStatus)
}
