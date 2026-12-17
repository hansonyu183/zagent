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

func TestCollaborationReplay(t *testing.T) {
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
		t.Fatal("platform not ready")
	}
	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, db, fn) }
	pending := func(id string, want collaboration.Request) {
		check(commit(func(tx pgx.Tx) error {
			got, e := collaboration.Review(ctx, tx, id, f.Users["bob"])
			if e != nil {
				return e
			}
			if got != want {
				t.Fatal("approval changed")
			}
			scope, e := collaboration.Approved(ctx, tx, id, want.TaskID, want.Responder)
			if !errors.Is(e, governance.Forbidden) || scope != (collaboration.Request{}) {
				t.Fatal("premature release")
			}
			return nil
		}))
	}
	if os.Getenv("ZA55_MODE") == "delivery" {
		var origin int64
		check(db.QueryRow(ctx, "SELECT (extract(epoch FROM clock_timestamp())*1000000)::bigint").Scan(&origin))
		requests := map[string]collaboration.Request{}
		for i := 0; i < 10; i++ {
			agent := fmt.Sprintf("load%d", i)
			ref := collaboration.BatchRef{Agent: agent, Plan: "pending", Occurrence: "purchase"}
			for _, q := range []scheduler.Request{
				{Action: "plan", Plan: ref.Plan, Task: "buyer: check payment status", Kind: "event"},
				{Action: "signal", Plan: ref.Plan, Kind: "event", Event: ref.Occurrence},
			} {
				raw, e := json.Marshal(q)
				check(e)
				if r := (scheduler.Queue{DB: db}).Handle(ctx, agent, q.Action == "signal", raw); r.Code != 200 {
					t.Fatalf("%s: %d", q.Action, r.Code)
				}
			}
			id, want := f.Ask("buyer", ref)
			requests[id] = want
		}
		_, err = fmt.Fprintln(in, "dispatch")
		check(err)
		check(stream.Decode(&ready))
		if ready != "parked" || len(requests) != 10 {
			t.Fatal("incomplete delivery")
		}
		reviewed := map[string]float64{}
		for id, request := range requests {
			pending(id, request)
			var ms float64
			check(db.QueryRow(ctx, "SELECT extract(epoch FROM clock_timestamp())*1000-$1::bigint/1000.0", origin).Scan(&ms))
			reviewed[request.Responder] = ms
		}
		_, err = fmt.Fprintln(in, origin)
		check(err)
		check(json.NewEncoder(in).Encode(reviewed))
		var delivery json.RawMessage
		check(stream.Decode(&delivery))
		t.Logf("delivery %s", delivery)
		return
	}
	var ref collaboration.BatchRef
	check(db.QueryRow(ctx, "SELECT agent,plan,occurrence FROM scheduler_batches WHERE state='waiting' AND plan='pending'").Scan(&ref.Agent, &ref.Plan, &ref.Occurrence))
	id, want := f.Ask("buyer", ref)
	pending(id, want)
	start := time.Now()
	_, err = fmt.Fprintln(in, "restart")
	check(err)
	var result json.RawMessage
	check(stream.Decode(&result))
	db.Reset()
	pending(id, want)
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
