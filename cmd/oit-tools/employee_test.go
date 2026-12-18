//go:build oit_wait

package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Test-only bridge. The management test receives neither the tool's secrets
// nor the AB rows. It requests fresh evidence through an inherited pipe.
func TestABEmployeeEvidence(t *testing.T) {
	key := os.Getenv("ZA43_EXECUTION")
	if key == "" {
		t.Skip("run tests/oit/employee.sh")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, "")
	check(err)
	defer db.Close()
	seal, err := hex.DecodeString(os.Getenv("ZAGENT_OIT_SEAL_KEY"))
	check(err)
	service, err := oit.NewToolService(ctx, db, os.Getenv("OIT_URL"), seal, os.Getenv("OIT_DELEGATION_KEY"))
	check(err)
	requests, err := newExecutions(ctx, db, seal)
	check(err)
	h := host{agent: "buyer", db: db, service: service, requests: requests}
	r, err := h.restore(ctx, key)
	check(err)
	cmd := exec.CommandContext(ctx, os.Getenv("ZA39_BIN")+"/decision", "-test.run=^TestABDeliveryDecision$")
	for _, name := range []string{"PGHOST", "PGPORT", "PGUSER", "PGPASSWORD", "PGDATABASE", "ZA39_BIN", "ZA46_EMPLOYEE_BIN", "ZA43_EXECUTION"} {
		cmd.Env = append(cmd.Env, name+"="+os.Getenv(name))
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	read, write, err := os.Pipe()
	check(err)
	defer read.Close()
	cmd.ExtraFiles = []*os.File{write}
	in, err := cmd.StdinPipe()
	check(err)
	err = cmd.Start()
	write.Close()
	check(err)
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			cmd.Wait()
		}
	}()
	send, receive := json.NewEncoder(in), json.NewDecoder(read)
	check(h.confirm(ctx, r, func(h *host, ctx context.Context, _ string, b oit.Binding, op string, current abCurrent) error {
		store := h.confirmations(b, op, current)
		for {
			var request string
			err := receive.Decode(&request)
			if err == io.EOF {
				return cmd.Wait()
			}
			check(err)
			evidence, err := store.Current(ctx, request)
			check(err)
			check(send.Encode(evidence))
		}
	}, nil))
}
