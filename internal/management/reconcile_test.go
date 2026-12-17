package management_test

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
	"github.com/hansonyu183/zagent/internal/management"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/oit/abprobe"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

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
	tool := abprobe.New(t, db, "buyer")
	_, err = db.Exec(ctx, `INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES('buyer','test','east','worker',true);
 INSERT INTO gov_templates VALUES('read','{"tool:oit":"confirm","operation:oit:sup.v_ab.by-number":"confirm"}');
 INSERT INTO gov_assignments VALUES('agent:buyer','read')`)
	check(err)
	const key = "execution-1"
	host := management.Confirmations{DB: db, Current: func(ctx context.Context, k string) (management.OperationEvidence, error) {
		if k != key {
			return management.OperationEvidence{}, oit.ErrDenied
		}
		b := oit.Binding{Agent: "buyer", Identity: oit.Identity{Ledger: "east", Operator: "worker"}}
		n, p, err := tool.Read(ctx, b)
		return management.OperationEvidence{Binding: b, Operation: "operation:oit:sup.v_ab.by-number", Target: n, Parameters: n, Baseline: p}, err
	}}
	if _, err = host.Reconcile(ctx, key); !errors.Is(err, governance.Conflict) {
		t.Fatal("missing request", err)
	}
	stop()
	record, err := host.Wait(ctx, key)
	check(err)
	if record.ID == "" || record.State != "waiting" {
		t.Fatal("expected pending request")
	}
	if r, err := host.Reconcile(ctx, key); err == nil || r != (management.Confirmation{}) {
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
	start()
	r, err := host.Reconcile(ctx, key)
	check(err)
	if r != record {
		t.Fatal("different receipt after restart")
	}
	verify()
	t.Logf("stopped and restarted: %.8s %s, no decision or consumption", r.ID, r.State)
}
