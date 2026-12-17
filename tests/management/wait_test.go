package management_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/endpoint"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Exercise the existing policy and scheduler boundaries separately. No tool,
// channel or approval handler is supplied by this test.
func TestConfirmationWait(t *testing.T) {
	if os.Getenv("ZA46_WAIT") != "1" {
		t.Skip("requires an empty local test database and dedicated management port")
	}
	if os.Getenv("PGHOST") != "127.0.0.1" || os.Getenv("PGDATABASE") != "za46wait" || os.Getenv("PGPORT") == "" || os.Getenv("ZAGENT_PORT") == "" {
		t.Fatal("set isolated database and management ports")
	}
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	build := exec.Command("go", "build", "-o", bin+"/", "../../cmd/zagent", "../../cmd/zagentctl")
	build.Stderr = os.Stderr
	check(build.Run())
	var secret [32]byte
	_, err := rand.Read(secret[:])
	check(err)
	password := hex.EncodeToString(secret[:])
	port := "ZAGENT_PORT=" + os.Getenv("ZAGENT_PORT")
	offline := func() {
		t.Helper()
		conn, err := net.DialTimeout("tcp", endpoint.Address(), time.Second)
		if conn != nil {
			conn.Close()
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			t.Fatal("expected connection refused", err)
		}
	}
	start := func() func() {
		cmd := exec.Command(filepath.Join(bin, "zagent"))
		cmd.Env = []string{port, "ZAGENT_PASSWORD=" + password}
		for _, key := range []string{"PGHOST", "PGPORT", "PGUSER", "PGDATABASE", "PGPASSWORD"} {
			cmd.Env = append(cmd.Env, key+"="+os.Getenv(key))
		}
		cmd.Stderr = os.Stderr
		check(cmd.Start())
		stop := func() {
			if cmd.ProcessState == nil {
				check(cmd.Process.Kill())
				_ = cmd.Wait()
			}
		}
		t.Cleanup(stop)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if c, e := net.DialTimeout("tcp", endpoint.Address(), time.Second); e == nil {
				c.Close()
				return stop
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("management startup timeout")
		return nil
	}
	observer, err := pgx.Connect(ctx, "")
	check(err)
	defer observer.Close(ctx)
	govern := func(action, body string, code int) string {
		t.Helper()
		cmd := exec.Command(filepath.Join(bin, "zagentctl"), "govern", action)
		cmd.Env = []string{port, "ZAGENT_OPERATOR=admin"}
		cmd.Stdin = strings.NewReader(password + "\n" + body + "\n")
		out, err := cmd.Output()
		var r struct {
			ID   string
			Code int
			Data struct{ Decision string }
		}
		check(json.Unmarshal(out, &r))
		if r.ID == "" || r.Code != code || (err != nil) != (code != 200) {
			t.Fatalf("%s code=%d err=%v", action, r.Code, err)
		}
		if action == "check" {
			check(observer.QueryRow(ctx, `SELECT 1 FROM management_operations WHERE id=$1 AND action='POST /governance/check' AND code=$2`, r.ID, r.Code).Scan(nil))
			t.Logf("policy %s %d %.8s", r.Data.Decision, r.Code, r.ID)
		}
		return r.Data.Decision
	}
	offline()
	stop := start()
	govern("create", `{"kind":"user","id":"owner"}`, 200)
	govern("create", `{"kind":"dedicated","id":"probe","owner":"owner","department":"test"}`, 200)
	govern("activate", `{"agent":"probe","enabled":true}`, 200)
	govern("template", `{"name":"trial","rules":{"tool:scheduler":"allow","tool:files":"allow","operation:files:send":"confirm"}}`, 200)
	govern("assign", `{"scope":"agent:probe","template":"trial"}`, 200)
	const operation = `{"agent":"probe","resource":"operation:files:send"}`
	confirm := func() {
		t.Helper()
		if govern("check", operation, 200) != "confirm" {
			t.Fatal("expected confirm")
		}
	}
	db, err := pgxpool.New(ctx, "")
	check(err)
	defer db.Close()
	_, err = db.Exec(ctx, scheduler.Schema)
	check(err)
	queue := scheduler.Queue{DB: db}
	call := func(host bool, q scheduler.Request, want int) any {
		t.Helper()
		line, err := json.Marshal(q)
		check(err)
		r := queue.Handle(ctx, "probe", host, line)
		if r.Code != want {
			t.Fatalf("%s got %d want %d", q.Action, r.Code, want)
		}
		return r.Data
	}
	confirm()
	plan := scheduler.Request{Action: "plan", Plan: "probe", Task: "synthetic", Resource: "operation:files:send"}
	call(false, plan, 403)
	// An allowed task can explicitly wait before a separate protected step.
	plan.Resource = "tool:files"
	call(false, plan, 200)
	tick := scheduler.Request{Action: "tick"}
	claim := scheduler.Request{Action: "claim"}
	call(true, tick, 200)
	first := call(false, claim, 200).(scheduler.Batch)
	attempt := scheduler.Request{Action: "wait", ID: first.ID, Attempt: first.Attempt, Progress: "before-send"}
	call(false, attempt, 200)
	state := func(want string, n int) {
		t.Helper()
		var got string
		var actualAttempt int
		check(observer.QueryRow(ctx, `SELECT state,attempt FROM scheduler_batches WHERE agent='probe' AND id=$1 AND progress='before-send'
 AND expires IS NULL AND operation_ref='' AND evidence=''`, first.ID).Scan(&got, &actualAttempt))
		if got != want || actualAttempt != n {
			t.Fatalf("got %s/%d want %s/%d", got, actualAttempt, want, n)
		}
		t.Logf("batch=%d attempt=%d %s", first.ID, actualAttempt, got)
	}
	resume := scheduler.Request{Action: "resume", ID: first.ID, Attempt: first.Attempt}
	stop()
	offline()
	call(true, tick, 200)
	call(false, resume, 403)
	call(false, scheduler.Request{Action: "submit", ID: first.ID, Attempt: first.Attempt, Reference: "synthetic"}, 409)
	if call(false, claim, 200) != nil {
		t.Fatal("waiting batch claimed while offline")
	}
	state("waiting", 1)
	start()
	state("waiting", 1)
	confirm()
	// Race two trusted queue commands for the same wait. Neither grants approval.
	line, err := json.Marshal(resume)
	check(err)
	codes := make(chan int, 2)
	for range 2 {
		go func() { codes <- queue.Handle(ctx, "probe", true, line).Code }()
	}
	a, b := <-codes, <-codes
	if !(a == 200 && b == 409 || a == 409 && b == 200) {
		t.Fatal("concurrent resume", a, b)
	}
	t.Logf("concurrent resume %d/%d", a, b)
	call(true, scheduler.Request{Action: "reject", ID: first.ID, Attempt: first.Attempt}, 409)
	second := call(false, claim, 200).(scheduler.Batch)
	if second.ID != first.ID || second.Attempt != 2 || second.Progress != attempt.Progress {
		t.Fatal("wrong continuation")
	}
	confirm()
	attempt.Attempt = second.Attempt
	call(false, attempt, 200)
	call(true, resume, 409)
	govern("template", `{"name":"trial","rules":{"tool:scheduler":"allow","tool:files":"deny"}}`, 200)
	govern("check", operation, 403)
	state("waiting", 2)
	// Negative control: host resume only queues. Revocation blocks claim.
	resume.Attempt = second.Attempt
	call(true, resume, 200)
	if call(false, claim, 200) != nil {
		t.Fatal("revoked task claimed")
	}
	status := call(false, scheduler.Request{Action: "status", ID: first.ID}, 200).(scheduler.Batch)
	if status.Blocked != "permission_denied" {
		t.Fatal("missing revocation reason")
	}
	state("queued", 2)
}
