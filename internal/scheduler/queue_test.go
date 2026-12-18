package scheduler

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSchedule(t *testing.T) {
	now := time.Date(2026, 12, 17, 0, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		text  string
		delta time.Duration
	}{
		{"每天08:00 整理", 23*time.Hour + 30*time.Minute}, {"每2小时整理", 2 * time.Hour}, {"每10分钟 整理", 10 * time.Minute},
	} {
		q := Request{Plan: "check", Text: tc.text}
		if q.parse(now) != nil || q.At.Sub(now) != tc.delta || q.Task != "整理" {
			t.Fatal(tc)
		}
	}
	q := Request{Plan: "bad", Text: "不定期整理"}
	if q.parse(now) == nil {
		t.Fatal("ambiguous schedule")
	}
}

// Run only against a new disposable database, see docs/scheduler.md.
func TestQueue(t *testing.T) {
	if os.Getenv("ZAGENT_QUEUE_TEST") != "1" {
		t.Skip("requires disposable database")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sql := func(s string) {
		t.Helper()
		if _, err := db.Exec(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	sql(governance.Schema + Schema + `
 INSERT INTO gov_agents(id,department,enabled) VALUES('a','sales',true);
 INSERT INTO gov_templates VALUES ('work','{"tool:scheduler":"allow","tool:files":"allow"}');
 INSERT INTO gov_assignments VALUES ('agent:a','work');`)
	s := Queue{DB: db}
	sql(`INSERT INTO recovery_plans(snapshot,agent,plan,original) VALUES('backup','a','heldplan','{}')`)
	if _, err := s.run(ctx, "a", true, Request{Action: "plan", Plan: "heldplan", Task: "test", Kind: "event"}); !errors.Is(err, conflict) {
		t.Fatalf("quarantined key reused: %v", err)
	}
	run := func(q Request) any {
		t.Helper()
		v, e := s.run(ctx, "a", true, q)
		if e != nil {
			t.Fatal(q, e)
		}
		return v
	}
	tick := func() { run(Request{Action: "tick"}) }
	claim := func() any { return run(Request{Action: "claim"}) }
	take := func(plan string) Batch {
		t.Helper()
		v := claim()
		b, ok := v.(Batch)
		if !ok || b.Plan != plan {
			t.Fatalf("want %s got %+v", plan, v)
		}
		return b
	}
	none := func() {
		t.Helper()
		if v := claim(); v != nil {
			t.Fatal(v)
		}
	}
	report := func(b Batch, action string) {
		t.Helper()
		run(Request{Action: action, ID: b.ID, Attempt: b.Attempt, Progress: "step", Evidence: "checked"})
	}
	for _, p := range []string{"background", "normal", "interactive", "urgent", "second"} {
		priority := p
		if p == "second" {
			priority = "urgent"
		}
		run(Request{Action: "plan", Plan: p, Task: p, Priority: priority})
	}
	tick()
	tick()
	first := take("urgent")
	none()
	report(first, "progress")
	report(first, "wait")
	report(take("second"), "done")
	reply := Request{Action: "resume", ID: first.ID, Attempt: first.Attempt}
	if _, err := s.run(ctx, "a", false, reply); err == nil {
		t.Fatal("self approval")
	}
	run(reply)
	if _, err := s.run(ctx, "a", true, reply); !errors.Is(err, conflict) {
		t.Fatal(err)
	}
	resumed := take("urgent")
	if resumed.ID != first.ID || resumed.Attempt != 2 || resumed.Progress != "step" {
		t.Fatal(resumed)
	}
	report(resumed, "done")
	for _, p := range []string{"interactive", "normal", "background"} {
		report(take(p), "done")
	}
	// Only a newer run of the same container can interrupt a live lease.
	run(Request{Action: "plan", Plan: "stop", Task: "stop"})
	tick()
	boot := time.Now()
	old := execution{container: "box", started: boot}
	fresh := execution{container: "box", started: boot.Add(time.Second)}
	attach := func(source execution) any {
		t.Helper()
		reply := s.handle(ctx, "a", false, []byte(`{"action":"claim"}`), source)
		if reply.Code != 200 {
			t.Fatal(reply)
		}
		return reply.Data
	}
	original := attach(old).(Batch)
	run(Request{Action: "submit", ID: original.ID, Attempt: original.Attempt, Reference: "pending"})
	if s.Handle(ctx, "a", false, []byte(`{"action":"claim","source":{}}`)).Code != 400 {
		t.Fatal("client supplied execution identity")
	}
	tick()
	for _, source := range []execution{old, {container: "box"}, {container: "other", started: fresh.started}} {
		if attach(source) != nil {
			t.Fatal("unproven restart", source)
		}
	}
	recovered := attach(fresh).(Batch)
	if recovered.ID != original.ID || recovered.Attempt != original.Attempt+1 || recovered.State != "checking" || recovered.Reference != "pending" {
		t.Fatal(recovered)
	}
	if attach(old) != nil || attach(fresh) != nil {
		t.Fatal("stale or repeated claim interrupted checking")
	}
	report(recovered, "unresolved")
	if attach(execution{container: "box", started: boot.Add(2 * time.Second)}) != nil {
		t.Fatal("replayed unresolved operation")
	}
	when := time.Now().Add(time.Hour)
	run(Request{Action: "plan", Plan: "later", Task: "later", At: &when})
	tick()
	none()
	run(Request{Action: "cancel", Plan: "later"})
	same := time.Now().Add(-time.Minute)
	for _, name := range []string{"zz", "aa"} {
		run(Request{Action: "plan", Plan: name, Task: name, At: &same})
	}
	tick()
	report(take("zz"), "done")
	report(take("aa"), "done")
	for _, kind := range []string{"event", "condition"} {
		run(Request{Action: "plan", Kind: kind, Plan: kind, Task: "observe"})
		q := Request{Action: "signal", Kind: kind, Plan: kind, Event: "edge"}
		if kind == "condition" {
			run(q)
			none()
			q.Met = true
		}
		run(q)
		if _, err := s.run(ctx, "a", true, q); !errors.Is(err, conflict) {
			t.Fatal(err)
		}
		report(take(kind), "denied")
		none()
	}
	start := time.Now().Add(-125 * time.Second)
	run(Request{Action: "plan", Plan: "period", Task: "period", At: &start, Period: 60})
	tick()
	b := take("period")
	none()
	run(Request{Action: "configure", Slots: 2})
	var wg sync.WaitGroup
	results := make(chan any, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := s.run(ctx, "a", false, Request{Action: "claim"})
			if e != nil {
				t.Error(e)
			}
			if v != nil {
				results <- v
			}
		}()
	}
	wg.Wait()
	if len(results) != 1 {
		t.Fatal(len(results))
	}
	other := (<-results).(Batch)
	if other.ID == b.ID || other.Scheduled.Sub(b.Scheduled) != time.Minute {
		t.Fatal(other)
	}
	report(b, "done")
	report(other, "done")
	report(take("period"), "done")
	run(Request{Action: "cancel", Plan: "period"})
	run(Request{Action: "plan", Plan: "retry", Task: "retry", Resource: "operation:files:call"})
	tick()
	sql(`UPDATE gov_templates SET rules=rules-'tool:files'`)
	var deniedID int64
	if err := db.QueryRow(ctx, "SELECT id FROM scheduler_batches WHERE plan='retry'").Scan(&deniedID); err != nil {
		t.Fatal(err)
	}
	if run(Request{Action: "status", ID: deniedID}).(Batch).Blocked != "permission_denied" {
		t.Fatal("missing denial")
	}
	if run(Request{Action: "tick"}) != nil {
		t.Fatal("revoked wake")
	}
	none()
	sql(`UPDATE gov_templates SET rules=rules||'{"tool:files":"allow"}'`)
	for i := 0; i < 4; i++ {
		b = take("retry")
		report(b, "network")
		none()
		sql("UPDATE scheduler_batches SET available=now() WHERE state='queued'")
	}
	if run(Request{Action: "status", ID: b.ID}).(Batch).State != "failed" {
		t.Fatal("retry budget")
	}
	run(Request{Action: "plan", Plan: "model", Task: "model"})
	tick()
	b = take("model")
	report(b, "model")
	none()
	sql("UPDATE scheduler_batches SET available=now() WHERE state='queued'")
	b = take("model")
	run(Request{Action: "submit", Reference: "effect", ID: b.ID, Attempt: b.Attempt})
	report(b, "network")
	sql("UPDATE gov_agents SET enabled=false")
	if _, e := s.run(ctx, "a", false, Request{Action: "claim"}); !errors.Is(e, governance.Forbidden) {
		t.Fatal(e)
	}
	sql("UPDATE gov_agents SET enabled=true")
	check := take("model")
	if check.State != "checking" || check.Reference != "effect" {
		t.Fatal(check)
	}
	report(check, "unresolved")
	none()
	report(check, "recheck")
	report(take("model"), "absent")
	b = take("model")
	if b.Reference != "" || b.Evidence != "checked" {
		t.Fatal(b)
	}
	run(Request{Action: "cancel", ID: b.ID})
	if _, err := s.run(ctx, "a", false, Request{Action: "done", ID: b.ID, Attempt: b.Attempt}); !errors.Is(err, conflict) {
		t.Fatal(err)
	}

	// Two different Agents compete for the last slot on one host.
	sql(`INSERT INTO gov_agents(id,department,enabled) VALUES('b','sales',true);
 INSERT INTO gov_assignments VALUES ('agent:b','work');`)
	run(Request{Action: "configure", Capacity: 1})
	for _, agent := range []string{"a", "b"} {
		for _, q := range []Request{{Action: "plan", Plan: "last", Task: "last"}, {Action: "tick"}} {
			if _, err := s.run(ctx, agent, true, q); err != nil {
				t.Fatal(err)
			}
		}
	}
	winners := make(chan string, 2)
	for _, agent := range []string{"a", "b"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := s.run(ctx, agent, false, Request{Action: "claim"})
			if e != nil {
				t.Error(e)
			}
			if v != nil {
				winners <- agent
			}
		}()
	}
	wg.Wait()
	if len(winners) != 1 {
		t.Fatal(len(winners))
	}
	winner := <-winners
	otherAgent := map[string]string{"a": "b", "b": "a"}[winner]
	if v, err := s.run(ctx, otherAgent, true, Request{Action: "tick"}); err != nil || v != nil {
		t.Fatal(v, err)
	}
	if _, err := s.run(ctx, winner, true, Request{Action: "cancel", Plan: "last"}); err != nil {
		t.Fatal(err)
	}
	if v, err := s.run(ctx, otherAgent, false, Request{Action: "claim"}); err != nil || v == nil {
		t.Fatal(v, err)
	}
}
