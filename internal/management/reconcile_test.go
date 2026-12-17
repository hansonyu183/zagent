package management

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/oit/abprobe"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func newABWaitHost(t *testing.T, db *pgxpool.Pool, requests map[string]string) Confirmations {
	t.Helper()
	tool := abprobe.New(t, db, "buyer")
	_, err := db.Exec(context.Background(), `INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES('buyer','test','east','worker',true);
 INSERT INTO gov_templates VALUES('read','{"tool:oit":"confirm","operation:oit:sup.v_ab.by-number":"confirm"}');
 INSERT INTO gov_assignments VALUES('agent:buyer','read')`)
	if err != nil {
		t.Fatal(err)
	}
	return Confirmations{DB: db, Current: func(ctx context.Context, k string) (OperationEvidence, error) {
		ledger, ok := requests[k]
		if !ok {
			return OperationEvidence{}, oit.ErrDenied
		}
		b := oit.Binding{Agent: "buyer", Identity: oit.Identity{Ledger: ledger, Operator: "worker"}}
		n, p, err := tool.Read(ctx, b)
		return OperationEvidence{Binding: b, Operation: "operation:oit:sup.v_ab.by-number", Target: n, Parameters: n, Baseline: p}, err
	}}
}

// This process is the trusted tool host. Only zagent owns the private listener.
func TestReconcile(t *testing.T) {
	name := os.Getenv("ZA39_DATABASE")
	if name == "" {
		t.Skip("run tests/oit/identity.sh reconcile")
	}
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := os.Getenv("ZA39_BIN")
	path := filepath.Join(dir, "confirm.sock")
	t.Setenv("ZAGENT_CONFIRM_SOCKET", path)
	binary := filepath.Join(dir, "zagent")
	build := exec.Command("go", "build", "-o", binary, "../../cmd/zagent")
	build.Stderr = os.Stderr
	check(build.Run())
	var secret [32]byte
	_, err := rand.Read(secret[:])
	check(err)
	start := func() func() {
		cmd := exec.Command(binary)
		cmd.Env = []string{"ZAGENT_PORT=0", "ZAGENT_PASSWORD=" + hex.EncodeToString(secret[:]), "ZAGENT_CONFIRM_SOCKET=" + path, "PGDATABASE=" + name}
		for _, k := range []string{"PGHOST", "PGPORT", "PGUSER", "PGPASSWORD"} {
			cmd.Env = append(cmd.Env, k+"="+os.Getenv(k))
		}
		cmd.Stderr = os.Stderr
		check(cmd.Start())
		stop := func() {
			if cmd.ProcessState == nil {
				check(cmd.Process.Signal(os.Interrupt))
				check(cmd.Wait())
			}
		}
		t.Cleanup(stop)
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if c, e := net.DialTimeout("unix", path, time.Second); e == nil {
				c.Close()
				return stop
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("manager failed to bind")
		return nil
	}
	stop := start()
	db, err := pgxpool.New(ctx, "dbname="+name)
	check(err)
	defer db.Close()
	observer, err := pgx.Connect(ctx, "dbname="+name)
	check(err)
	defer observer.Close(ctx)
	const key = "execution-1"
	const interrupted = "execution-2"
	host := newABWaitHost(t, db, map[string]string{key: "east", interrupted: "east"})
	if _, err = host.Reconcile(ctx, key); !errors.Is(err, governance.Conflict) {
		t.Fatal("missing request", err)
	}
	stop()
	record, err := host.Wait(ctx, key)
	check(err)
	if record.ID == "" || record.State != "waiting" {
		t.Fatal("expected pending request")
	}
	if r, err := host.Reconcile(ctx, key); err == nil || r != (Confirmation{}) {
		t.Fatal("reconciled without manager")
	}
	verify := func() {
		t.Helper()
		var count int
		check(observer.QueryRow(ctx, `SELECT count(*) FROM management_confirmations WHERE request_key=$1 AND id=$2 AND state='waiting' AND decided_at IS NULL AND consumed_at IS NULL`, key, record.ID).Scan(&count))
		if count != 1 {
			t.Fatal("waiting record mismatch")
		}
	}
	verify()
	stop = start()
	r, err := host.Reconcile(ctx, key)
	check(err)
	if r != record {
		t.Fatal("different receipt after restart")
	}
	verify()
	t.Logf("stopped and restarted: %.8s %s, no decision or consumption", r.ID, r.State)

	// Only this D-side fixture signs and decides. No proof travels on the socket.
	sign := testChoices(t)
	approve := func(id string) {
		t.Helper()
		check(host.decide(ctx, id, sign(id, oit.Identity{Ledger: "east", Operator: "worker"}, "approved")))
	}
	approve(record.ID)
	watch := func() *ManagerWatch {
		t.Helper()
		w, err := WatchManager(ctx)
		check(err)
		t.Cleanup(func() { w.Close() })
		return w
	}
	state := func(id string) string {
		t.Helper()
		var result string
		check(observer.QueryRow(ctx, `SELECT state FROM management_confirmations WHERE id=$1 AND decided_at IS NOT NULL AND (consumed_at IS NOT NULL)=(state='consumed')`, id).Scan(&result))
		return result
	}
	prior := watch()
	check(prior.Ready())
	stop()
	host.Ready = prior.Ready
	if host.Consume(ctx, record.ID, key) == nil || state(record.ID) != "approved" {
		t.Fatal("consumed during downtime")
	}
	stop = start()
	// Replace the process while the source is being rechecked. The old stream
	// must fail before the update, even though the new listener is healthy.
	mid := host
	mid.Ready = watch().Ready
	mid.Current = func(ctx context.Context, k string) (OperationEvidence, error) {
		op, err := host.Current(ctx, k)
		stop()
		stop = start()
		return op, err
	}
	if mid.Consume(ctx, record.ID, key) == nil || state(record.ID) != "approved" {
		t.Fatal("consumption spanned a restart")
	}
	approved, err := host.Reconcile(ctx, key)
	check(err)
	if approved.ID != record.ID || approved.State != "approved" {
		t.Fatal("lost approval")
	}
	host.Ready = watch().Ready
	check(host.Consume(ctx, record.ID, key))
	check(host.Ready())
	if state(record.ID) != "consumed" || !errors.Is(host.Consume(ctx, record.ID, key), governance.Conflict) {
		t.Fatal("approval not consumed exactly once")
	}
	t.Logf("%.8s approved during stop and restart, consumed once on fresh connection", record.ID)

	// Stop after the independent observer can see the commit, before the final
	// challenge. The stored consumption cannot be reported as a release permit.
	second, err := host.Wait(ctx, interrupted)
	check(err)
	approve(second.ID)
	last := watch()
	stopped := false
	host.Ready = func() error {
		if state(second.ID) == "consumed" {
			stop()
			stopped = true
		}
		return last.Ready()
	}
	if host.Consume(ctx, second.ID, interrupted) == nil || !stopped {
		t.Fatal("manager loss after commit was not reported")
	}
	start()
	result, err := host.Reconcile(ctx, interrupted)
	check(err)
	if result.ID != second.ID || result.State != "consumed" {
		t.Fatal("lost committed consumption")
	}
	t.Logf("%.8s committed, post-commit manager unavailable, no release", second.ID)
}
