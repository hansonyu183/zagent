// Compiled only in the disposable #125 integration tree.
package collaboration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/tests/management/collabfixture"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestApprovalRestart(t *testing.T) {
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, "dbname="+os.Getenv("ZA39_DATABASE"))
	check(err)
	defer db.Close()
	f := collabfixture.New(t, ctx, db)
	_, err = db.Exec(ctx, scheduler.TaskSchema)
	check(err)
	cmd := exec.Command("python3", "-B", "../../tests/scheduler/collaboration.py")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	check(err)
	out, err := cmd.StdoutPipe()
	check(err)
	check(cmd.Start())
	defer func() { in.Close(); check(cmd.Wait()) }()
	stream := json.NewDecoder(out)
	var ready string
	check(stream.Decode(&ready))
	if ready != "ready" {
		t.Fatal("no waiting batch")
	}
	var ref collaboration.BatchRef
	check(db.QueryRow(ctx, "SELECT agent,plan,occurrence FROM scheduler_batches WHERE state='waiting' AND plan='pending'").Scan(&ref.Agent, &ref.Plan, &ref.Occurrence))
	id, want := f.Ask("buyer", ref)
	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, db, fn) }
	pending := func() {
		check(commit(func(tx pgx.Tx) error {
			got, e := collaboration.Review(ctx, tx, id, f.Users["bob"])
			if e != nil {
				return e
			}
			if got != want {
				t.Fatal("approval changed")
			}
			scope, e := collaboration.Approved(ctx, tx, id, want.TaskID, ref.Agent)
			if !errors.Is(e, governance.Forbidden) || scope != (collaboration.Request{}) {
				t.Fatal("premature release")
			}
			return nil
		}))
	}
	pending()
	start := time.Now()
	_, err = fmt.Fprintln(in, "restart")
	check(err)
	var result json.RawMessage
	check(stream.Decode(&result))
	db.Reset()
	pending()
	elapsed := time.Since(start)
	t.Logf("restored same approval in %v; %s", elapsed, result)
	if elapsed > 2*time.Minute {
		t.Fatal("over two minutes")
	}
	decide := func() error {
		return commit(func(tx pgx.Tx) error { return collaboration.Decide(ctx, tx, id, f.Users["bob"], "approved") })
	}
	check(decide())
	if !errors.Is(decide(), governance.Forbidden) {
		t.Fatal("duplicate decision accepted")
	}
	check(commit(func(tx pgx.Tx) error {
		got, e := collaboration.Approved(ctx, tx, id, want.TaskID, ref.Agent)
		if e != nil {
			return e
		}
		if got != want {
			t.Fatal("wrong approved scope")
		}
		return nil
	}))
	_, err = fmt.Fprintln(in, "approved")
	check(err)
	check(stream.Decode(&result))
	t.Logf("after approval %s", result)
}
