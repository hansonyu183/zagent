package management

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/abgate"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Exercise the shipped commands with synthetic evidence only. Never call an
// OIT business action. Use a fresh disposable database and private directory.
func TestDecisionHost(t *testing.T) {
	dir := os.Getenv("ZA46_CONFIRM_BIN")
	if dir == "" {
		t.Skip("see docs/management.md")
	}
	if os.Getenv("PGDATABASE") != "za46decision" || os.Getenv("PGHOST") != dir || !filepath.IsAbs(dir) {
		t.Fatal("expected disposable local cluster")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sign := testChoices(t)
	t.Setenv("ZAGENT_CONFIRM_SOCKET", filepath.Join(dir, "receipts"))
	t.Setenv("ZAGENT_CONFIRM_CURRENT_SOCKET", filepath.Join(dir, "current"))
	t.Setenv("ZAGENT_DECISION_SOCKET", filepath.Join(dir, "decisions"))
	t.Setenv("ZAGENT_PORT", "0")
	t.Setenv("ZAGENT_PASSWORD", "synthetic")
	manager := exec.CommandContext(ctx, filepath.Join(dir, "zagent"))
	for _, name := range []string{"PGHOST", "PGPORT", "PGDATABASE", "PGUSER", "ZAGENT_PORT", "ZAGENT_PASSWORD", "ZAGENT_CONFIRM_SOCKET", "ZAGENT_CONFIRM_PUBLIC_KEY", "ZAGENT_CONFIRM_CURRENT_SOCKET", "ZAGENT_DECISION_SOCKET"} {
		manager.Env = append(manager.Env, name+"="+os.Getenv(name))
	}
	manager.Stderr = os.Stderr
	check(manager.Start())
	defer func() { manager.Process.Signal(os.Interrupt); check(manager.Wait()) }()
	for {
		if _, e := os.Stat(os.Getenv("ZAGENT_DECISION_SOCKET")); e == nil {
			break
		}
		check(ctx.Err())
		time.Sleep(time.Millisecond * 20)
	}
	db, err := pgxpool.New(ctx, "")
	check(err)
	defer db.Close()
	_, err = db.Exec(ctx, `INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES('buyer','test','east','worker',true);
 INSERT INTO oit_agents VALUES('buyer','user');
 INSERT INTO oit_bindings(agent,ledger,operator,is_primary,state) VALUES('buyer','east','worker',true,'active');
 INSERT INTO gov_templates VALUES('trial','{"tool:oit":"confirm"}');
 INSERT INTO gov_assignments VALUES('agent:buyer','trial')`)
	check(err)
	const request = "original"
	current := OperationEvidence{Binding: oit.Binding{Agent: "buyer", Identity: oit.Identity{Ledger: "east", Operator: "worker"}},
		Operation: "operation:oit:sup.v_ab.by-number", Target: sha256.Sum256([]byte("target")), Parameters: sha256.Sum256([]byte("args")), Baseline: sha256.Sum256([]byte("version"))}
	store := Confirmations{DB: db, Current: func(context.Context, string) (OperationEvidence, error) { return current, nil }}
	wait, err := store.Wait(ctx, request)
	check(err)
	proof := sign(wait.ID, current.Binding.Identity, "approved")
	submit := func(proof string, want bool) {
		t.Helper()
		cmd := exec.CommandContext(ctx, filepath.Join(dir, "zagent-confirm"))
		cmd.Env = []string{"ZAGENT_DECISION_SOCKET=" + os.Getenv("ZAGENT_DECISION_SOCKET")}
		cmd.Stdin = strings.NewReader(wait.ID + " " + proof)
		out, e := cmd.Output()
		if (e == nil) != want || (string(out) == "recorded\n") != want {
			t.Fatal("decision command", e)
		}
	}
	submit(proof, false) // no source
	got, err := store.Reconcile(ctx, request)
	check(err)
	if got != wait || got.State != "waiting" {
		t.Fatal("changed without current evidence")
	}
	source, err := abgate.Listen(os.Getenv("ZAGENT_CONFIRM_CURRENT_SOCKET"))
	check(err)
	defer source.Close()
	checked := make(chan error, 1)
	go func() {
		c, e := source.Accept()
		if e == nil {
			defer c.Close()
			var key string
			e = json.NewDecoder(c).Decode(&key)
			if e == nil && key != request {
				e = errors.New("wrong original key")
			}
			if e == nil {
				e = json.NewEncoder(c).Encode(current)
			}
		}
		checked <- e
	}()
	submit(proof, true)
	check(<-checked)
	check(source.Close())
	submit(sign(wait.ID, current.Binding.Identity, "rejected"), false)
	got, err = store.Reconcile(ctx, request)
	check(err)
	if got.ID != wait.ID || got.State != "approved" {
		t.Fatal("wrong original receipt")
	}
	watch, err := WatchManager(ctx)
	check(err)
	defer watch.Close()
	store.Ready = watch.Ready
	current.Operation = "operation:oit:sup.v_ab.edit"
	if !errors.Is(store.Consume(ctx, got.ID, request), governance.Conflict) {
		t.Fatal("cross-operation approval")
	}
	current.Operation = "operation:oit:sup.v_ab.by-number"
	check(store.Consume(ctx, got.ID, request))
	if !errors.Is(store.Consume(ctx, got.ID, request), governance.Conflict) {
		t.Fatal("duplicate consumption")
	}
	check(db.QueryRow(ctx, `SELECT 1 FROM management_confirmations WHERE id=$1 AND state='consumed' AND consumed_at IS NOT NULL
 AND (SELECT count(*) FROM management_operations WHERE status=$1::text AND action='confirmation/approved')=1`, got.ID).Scan(nil))
}
