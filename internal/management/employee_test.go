package management

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Test-only handoff for the synthetic west/worker AB-1 case. The integration
// harness supplies its own trusted Current and existing execution key.
func decideEmployeeAB(t *testing.T, store Confirmations, key string) Confirmation {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	record, err := store.receipt(ctx, key, false)
	check(err)
	if record.State != "waiting" {
		t.Fatal("expected original waiting request")
	}
	cmd := exec.CommandContext(ctx, os.Getenv("ZA46_EMPLOYEE_BIN"), "-config", filepath.Join(os.Getenv("ZA39_BIN"), "config"))
	for _, k := range []string{"PGHOST", "PGPORT", "PGUSER", "PGPASSWORD"} {
		cmd.Env = append(cmd.Env, k+"="+os.Getenv(k))
	}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	check(err)
	out, err := cmd.StdoutPipe()
	check(err)
	check(cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	// Pin the dedicated test key on the inherited pipe before supplying any ID.
	dec := json.NewDecoder(out)
	var public, approved, rejected string
	check(dec.Decode(&public))
	t.Setenv("ZAGENT_CONFIRM_PUBLIC_KEY", public)
	check(json.NewEncoder(in).Encode(record.ID))
	check(in.Close())
	check(dec.Decode(&approved))
	check(dec.Decode(&rejected))
	check(cmd.Wait())
	check(store.decide(ctx, record.ID, approved))
	if err := store.decide(ctx, record.ID, rejected); !errors.Is(err, governance.Conflict) {
		t.Fatalf("opposite decision: %v", err)
	}
	after, err := store.receipt(ctx, key, false)
	check(err)
	if after.ID != record.ID || after.State != "approved" {
		t.Fatal("first decision lost")
	}
	return after
}

func TestEmployeeDecision(t *testing.T) {
	name := os.Getenv("ZA39_DATABASE")
	if name == "" {
		t.Skip("run tests/management/employee.sh")
	}
	if os.Getenv("ZA46_EMPLOYEE_BIN") == "" || os.Getenv("PGHOST") != "127.0.0.1" || os.Getenv("PGPORT") == "" {
		t.Fatal("requires isolated employee fixture")
	}
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, "dbname="+name)
	check(err)
	defer db.Close()
	check(Register(http.NewServeMux(), db, ""))
	const key = "employee-ab"
	store := newABWaitHost(t, db, map[string]string{key: "west"})
	r, err := store.Wait(ctx, key)
	check(err)
	decided := decideEmployeeAB(t, store, key)
	observer, err := pgx.Connect(ctx, "dbname="+name)
	check(err)
	defer observer.Close(ctx)
	check(observer.QueryRow(ctx, `SELECT 1 FROM management_confirmations WHERE request_key=$1 AND id=$2 AND state='approved' AND decided_at IS NOT NULL AND consumed_at IS NULL`, key, r.ID).Scan(nil))
	t.Logf("%.8s waiting -> %s, opposite decision refused, not consumed", r.ID, decided.State)
}
