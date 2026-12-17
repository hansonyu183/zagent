// Package scheduler persists per-Agent queues. Host adapters supply the
// authenticated Agent identity separately from the untrusted request.
package scheduler

import (
	"context"
	_ "embed"
	"errors"
	"time"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var Schema string

var invalid = errors.New("invalid request")
var conflict = errors.New("stale or duplicate")

type Request struct {
	Action, Plan, Task, Text, Kind, Event, Priority, Resource string
	At                                                        *time.Time
	Period                                                    int
	Met                                                       bool
	ID                                                        int64
	Attempt                                                   int
	Progress, Reference, Evidence                             string
	Slots, Lease, NetworkDelay, ModelDelay                    int
	NetworkLimit, ModelLimit                                  *int
}

type Batch struct {
	ID                            int64
	Plan, Task, State             string
	Scheduled                     time.Time
	Attempt                       int
	Progress, Reference, Evidence string
}

type limits struct{ slots, lease, networkLimit, modelLimit, networkDelay, modelDelay int }

func changed(tag pgconn.CommandTag, err error) error {
	if err == nil && tag.RowsAffected() != 1 {
		return conflict
	}
	return err
}

func allowed(ctx context.Context, tx pgx.Tx, agent, resource string) error {
	if resource == "" {
		return nil
	}
	decision, err := governance.CheckPolicy(ctx, tx, governance.Check{Agent: agent, Resource: resource})
	if err == nil && decision.(map[string]string)["decision"] != "allow" {
		return governance.Forbidden
	}
	return err
}

type Queue struct{ DB *pgxpool.Pool }

// Every writer takes the same Agent row lock before checking capacity,
// authorizations or attempt numbers. Different Agents progress independently.
func (s Queue) run(ctx context.Context, agent string, host bool, q Request) (result any, err error) {
	if !sandbox.ValidAgentID(agent) {
		return nil, invalid
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		switch q.Action {
		case "signal", "configure", "tick", "resume", "reject", "recheck":
			if !host {
				return governance.Forbidden
			}
		}
		if q.Action == "plan" || q.Action == "configure" {
			if _, err := tx.Exec(ctx, "INSERT INTO scheduler_agents(agent) VALUES($1) ON CONFLICT DO NOTHING", agent); err != nil {
				return err
			}
		}
		var l limits
		if err := tx.QueryRow(ctx, `SELECT slots,lease_seconds,network_limit,model_limit,network_delay,model_delay
 FROM scheduler_agents WHERE agent=$1 FOR UPDATE`, agent).Scan(&l.slots, &l.lease, &l.networkLimit, &l.modelLimit, &l.networkDelay, &l.modelDelay); err != nil {
			return err
		}
		switch q.Action {
		case "configure":
			if q.Slots < 0 || q.Lease < 0 || q.NetworkDelay < 0 || q.ModelDelay < 0 || q.NetworkLimit != nil && *q.NetworkLimit < 0 || q.ModelLimit != nil && *q.ModelLimit < 0 {
				return invalid
			}
			_, err := tx.Exec(ctx, `UPDATE scheduler_agents SET slots=coalesce(nullif($2,0),slots),lease_seconds=coalesce(nullif($3,0),lease_seconds),
 network_limit=coalesce($4,network_limit),model_limit=coalesce($5,model_limit),
 network_delay=coalesce(nullif($6,0),network_delay),model_delay=coalesce(nullif($7,0),model_delay) WHERE agent=$1`, agent, q.Slots, q.Lease, q.NetworkLimit, q.ModelLimit, q.NetworkDelay, q.ModelDelay)
			return err
		case "signal":
			return signal(ctx, tx, agent, q)
		case "resume", "reject", "recheck":
			return resolve(ctx, tx, agent, q)
		case "tick":
			if err := materialize(ctx, tx, agent); err != nil {
				return err
			}
		}
		if !(host && q.Action == "cancel") {
			if err := allowed(ctx, tx, agent, "operation:scheduler:call"); err != nil {
				if q.Action == "tick" && errors.Is(err, governance.Forbidden) {
					return nil
				}
				return err
			}
		}
		switch q.Action {
		case "plan":
			return plan(ctx, tx, agent, q)
		case "cancel":
			return cancel(ctx, tx, agent, q)
		case "status":
			var b Batch
			err := tx.QueryRow(ctx, `SELECT id,plan,state,scheduled,attempt,progress,operation_ref,evidence
 FROM scheduler_batches WHERE agent=$1 AND id=$2`, agent, q.ID).Scan(&b.ID, &b.Plan, &b.State, &b.Scheduled, &b.Attempt, &b.Progress, &b.Reference, &b.Evidence)
			result = b
			return err
		case "tick", "claim":
			var err error
			result, err = next(ctx, tx, agent, l, q.Action == "claim")
			return err
		default:
			return report(ctx, tx, agent, l, q)
		}
	})
	return
}

// An interrupted execution never re-enters the work queue as a fresh attempt.
// The Agent must reconcile the original batch first.
func next(ctx context.Context, tx pgx.Tx, agent string, l limits, claim bool) (any, error) {
	if _, err := tx.Exec(ctx, `UPDATE scheduler_batches SET state='verify',expires=NULL
 WHERE agent=$1 AND state IN ('running','checking') AND expires<=clock_timestamp()`, agent); err != nil {
		return nil, err
	}
	var active int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM scheduler_batches WHERE agent=$1 AND state IN ('running','checking')", agent).Scan(&active); err != nil {
		return nil, err
	}
	if claim && active >= l.slots {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT b.id,p.resource FROM scheduler_batches b JOIN scheduler_plans p USING(agent,plan)
 WHERE b.agent=$1 AND (
  ($2 AND b.state IN ('queued','verify') AND b.available<=clock_timestamp())
  OR ($3 AND b.state IN ('running','checking')))
 ORDER BY (b.state='verify') DESC,p.priority,b.available,b.id`, agent, active < l.slots, !claim)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		ID       int64
		Resource string
	}
	jobs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
	if err != nil {
		return nil, err
	}
	for _, job := range jobs {
		err := allowed(ctx, tx, agent, job.Resource)
		if errors.Is(err, governance.Forbidden) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !claim {
			return true, nil
		}
		var b Batch
		err = tx.QueryRow(ctx, `UPDATE scheduler_batches b SET state=CASE WHEN state='verify' THEN 'checking' ELSE 'running' END,attempt=attempt+1,
 expires=clock_timestamp()+$2*interval '1 second' FROM scheduler_plans p
 WHERE b.id=$1 AND b.agent=p.agent AND b.plan=p.plan
 RETURNING b.id,b.plan,p.task,b.state,b.scheduled,b.attempt,b.progress,b.operation_ref,b.evidence`, job.ID, l.lease).Scan(&b.ID, &b.Plan, &b.Task, &b.State, &b.Scheduled, &b.Attempt, &b.Progress, &b.Reference, &b.Evidence)
		return b, err
	}
	return nil, nil
}
