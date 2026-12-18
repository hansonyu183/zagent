package taskclient_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/internal/taskclient"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { oittest.Run(m) }

func TestTimeReceipt(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, "")
	must(err)
	defer db.Close()
	inbox, err := pgxpool.New(ctx, "dbname=inbox")
	must(err)
	defer inbox.Close()
	_, err = inbox.Exec(ctx, freehand.Schema)
	must(err)
	_, err = db.Exec(ctx, scheduler.Schema)
	must(err)
	key := make([]byte, 32)
	_, err = rand.Read(key)
	must(err)
	ids, err := oit.NewToolService(ctx, db, oittest.Server, key, oittest.CallerKey)
	must(err)
	b := oit.Binding{Agent: "buyer", Identity: oit.Identity{Ledger: "east", Operator: "worker"}}
	login := oittest.LoginAs(t, b.Ledger, b.Operator)
	must(ids.Connect(ctx, b, login.Token))
	must(ids.Authorize(ctx, b, login.Token, login.CSRF))
	fmt.Println("bound")
	var signal string
	_, err = fmt.Scanln(&signal)
	must(err)
	if signal != "installed" {
		t.Fatal("installation missing")
	}
	dir := os.Getenv("ZA39_BIN")
	socket := dir + "/ab.sock"
	t.Setenv(oit.ABReferenceSocket, socket)
	tool := func(ctx context.Context, arg string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, dir+"/oit-tools", arg)
		cmd.Env = append(os.Environ(), "OIT_URL="+oittest.Server, "OIT_DELEGATION_KEY="+oittest.CallerKey, "ZAGENT_OIT_SEAL_KEY="+hex.EncodeToString(key))
		return cmd
	}
	server := tool(context.Background(), "-ab-reference")
	server.Stderr = os.Stderr
	must(server.Start())
	defer func() { server.Process.Signal(os.Interrupt); must(server.Wait()) }()
	for n := 0; ; n++ {
		if _, err := os.Stat(socket); err == nil {
			break
		}
		if n == 100 {
			t.Fatal("source service unavailable")
		}
		time.Sleep(30 * time.Millisecond)
	}
	q := scheduler.Queue{DB: db}
	call := func(r scheduler.Request) any {
		t.Helper()
		raw, err := json.Marshal(r)
		must(err)
		reply := q.Handle(ctx, b.Agent, r.Action == "tick", raw)
		if reply.Code != 200 {
			t.Fatalf("%s status %d", r.Action, reply.Code)
		}
		return reply.Data
	}
	call(scheduler.Request{Action: "plan", Plan: "read", Task: "west AB-2", Resource: taskclient.Resource})
	call(scheduler.Request{Action: "tick"})
	claim := scheduler.Request{Action: "claim"}
	first := call(claim).(scheduler.Batch)
	calls := 0
	client := taskclient.Client{Queue: q, Owner: b.Identity, Plan: "read", Number: "AB-1", Returns: inbox,
		Tool: func(ctx context.Context, agent string) *exec.Cmd {
			calls++
			return tool(ctx, agent)
		}}
	ref, err := client.Run(ctx, b.Agent, first.ID, first.Attempt)
	must(err)
	call(scheduler.Request{Action: "unknown", ID: first.ID, Attempt: first.Attempt})
	second := call(claim).(scheduler.Batch)
	if second.State != "checking" || second.ID != first.ID || second.Reference != ref {
		t.Fatal("lost checkpoint")
	}
	if _, err = client.Run(ctx, b.Agent, first.ID, first.Attempt); err == nil {
		t.Fatal("old attempt accepted")
	}
	evidence, err := client.Run(ctx, b.Agent, second.ID, second.Attempt)
	must(err)
	if evidence != ref || calls != 1 {
		t.Fatal("repeated execution")
	}
	call(scheduler.Request{Action: "verified", ID: second.ID, Attempt: second.Attempt, Evidence: evidence})
}
