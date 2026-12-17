// Package scheduler persists per-Agent queues. Host adapters supply the
// authenticated Agent identity separately from the untrusted request.
package scheduler

import (
	"context"
	_ "embed"
	"errors"
	"time"

	"github.com/hansonyu183/zagent/internal/abgate"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var queueSchema string

//go:embed recovery.sql
var RecoverySchema string

var Schema = queueSchema + RecoverySchema

var invalid = errors.New("invalid request")
var conflict = errors.New("stale or duplicate")

type execution struct {
	container string
	started   time.Time
	freehand  bool
}

type Request struct {
	target                                                    *TimeTarget
	handoff                                                   *TimeClaim
	register                                                  func(pgx.Tx) (string, error)
	source                                                    execution
	Action, Plan, Task, Text, Kind, Event, Priority, Resource string
	At                                                        *time.Time
	Period                                                    int
	Met                                                       bool
	ID                                                        int64
	Attempt                                                   int
	Progress, Reference, Evidence                             string
	Capacity, Slots, Lease, NetworkDelay, ModelDelay          int
	NetworkLimit, ModelLimit                                  *int
}

type Batch struct {
	ID                            int64
	Plan, Task, State, Blocked    string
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

const Permission = "operation:scheduler:call"

// Allowed checks one permission against the live policy in this transaction.
func Allowed(ctx context.Context, tx pgx.Tx, agent, resource string) error {
	if resource == "" {
		return nil
	}
	decision, err := governance.CheckPolicy(ctx, tx, governance.Check{Agent: agent, Resource: resource})
	if err == nil && decision.(map[string]string)["decision"] != "allow" {
		return governance.Forbidden
	}
	return err
}

type Queue struct {
	DB *pgxpool.Pool
	// RegisterTime must bind this exact occurrence in tx and return its UUID.
	RegisterTime func(ctx context.Context, tx pgx.Tx, agent, plan, occurrence string) (string, error)
}

// Every writer takes the same Agent row lock before checking capacity,
// authorizations or attempt numbers. The host slot lock serializes final admission across Agents.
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
			if q.Capacity < 0 || q.Slots < 0 || q.Lease < 0 || q.NetworkDelay < 0 || q.ModelDelay < 0 || q.NetworkLimit != nil && *q.NetworkLimit < 0 || q.ModelLimit != nil && *q.ModelLimit < 0 {
				return invalid
			}
			if q.Capacity > 0 {
				if _, err := tx.Exec(ctx, "UPDATE scheduler_host SET capacity=$1", q.Capacity); err != nil {
					return err
				}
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
			if err := s.materialize(ctx, tx, agent); err != nil {
				return err
			}
		}
		if !(host && q.Action == "cancel") {
			if err := Allowed(ctx, tx, agent, Permission); err != nil {
				if q.Action == "tick" && errors.Is(err, governance.Forbidden) {
					return nil
				}
				return err
			}
		}
		if q.handoff != nil {
			return handoff(ctx, tx, agent, q)
		}
		switch q.Action {
		case "plan":
			return plan(ctx, tx, agent, q)
		case "cancel":
			return cancel(ctx, tx, agent, q)
		case "status":
			var b Batch
			var resource string
			err := tx.QueryRow(ctx, `SELECT b.id,b.plan,b.state,b.scheduled,b.attempt,b.progress,b.operation_ref,b.evidence,p.resource
 FROM scheduler_batches b JOIN scheduler_plans p USING(agent,plan) WHERE b.agent=$1 AND b.id=$2`, agent, q.ID).Scan(&b.ID, &b.Plan, &b.State, &b.Scheduled, &b.Attempt, &b.Progress, &b.Reference, &b.Evidence, &resource)
			if err != nil {
				return err
			}
			switch b.State {
			case "queued", "verify", "running", "checking":
				if err := Allowed(ctx, tx, agent, resource); err != nil {
					if !errors.Is(err, governance.Forbidden) {
						return err
					}
					b.Blocked = "permission_denied"
				}
			}
			result = b
			return nil
		case "tick", "claim":
			if q.source.freehand {
				f, c, err := taskDeployment(ctx, tx, agent)
				if err != nil {
					return err
				}
				if err = f.CheckClient(ctx, tx, agent, c.AppliedVersion, c.Digest, q.source.container, q.source.started); err != nil {
					return err
				}
			}
			var err error
			result, err = next(ctx, tx, agent, l, q)
			return err
		default:
			return report(ctx, tx, agent, l, q)
		}
	})
	return
}

// An interrupted execution never re-enters the work queue as a fresh attempt.
// The Agent must reconcile the original batch first.
func next(ctx context.Context, tx pgx.Tx, agent string, l limits, q Request) (any, error) {
	claim := q.Action == "claim"
	var started *time.Time
	if !q.source.started.IsZero() {
		started = &q.source.started
	}
	if _, err := tx.Exec(ctx, `UPDATE scheduler_batches SET state='verify',expires=NULL
 WHERE agent=$1 AND state IN ('running','checking') AND
 (expires<=clock_timestamp() OR (container_id=$2 AND container_started<$3))`, agent, q.source.container, started); err != nil {
		return nil, err
	}
	// Do not hold the global slot lock during external permission checks.
	var capacity, active, total int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM scheduler_batches WHERE agent=$1 AND state IN ('running','checking') AND expires>clock_timestamp()", agent).Scan(&active); err != nil {
		return nil, err
	}
	free := active < l.slots
	if claim && !free {
		return nil, nil
	}
	// A shared permission can cover distinct AB targets and collaboration tasks.
	rows, err := tx.Query(ctx, `SELECT id,resource,plan,occurrence,attempt,instance,snapshot,active,task_id FROM (
 SELECT DISTINCT ON (p.resource,CASE WHEN g.instance IS NOT NULL OR b.collaboration_id IS NOT NULL THEN b.id END,b.state IN ('running','checking'))
 b.id,p.resource,b.plan,b.occurrence,b.attempt+1 AS attempt,coalesce(g.instance::text,'') AS instance,
 coalesce(g.snapshot,'') AS snapshot,b.state IN ('running','checking') AS active,coalesce(b.collaboration_id::text,'') AS task_id,b.state='verify' AS recovery,p.priority,b.available
 FROM scheduler_batches b JOIN scheduler_plans p USING(agent,plan)
 LEFT JOIN scheduler_ab_scope g USING(agent,plan)
 WHERE b.agent=$1 AND (($2 AND b.state IN ('queued','verify') AND b.available<=clock_timestamp())
 OR ($3 AND b.state IN ('running','checking')))
 ORDER BY p.resource,CASE WHEN g.instance IS NOT NULL OR b.collaboration_id IS NOT NULL THEN b.id END,active,recovery DESC,p.priority,b.available,b.id
 ) AS candidates ORDER BY active DESC,recovery DESC,priority,available,id`, agent, free, !claim)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		ID                         int64
		Resource, Plan, Occurrence string
		Attempt                    int64
		Instance, Snapshot         string
		Active                     bool
		TaskID                     string
	}
	jobs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
	if err != nil {
		return nil, err
	}
	for _, job := range jobs {
		if err := Allowed(ctx, tx, agent, job.Resource); err != nil {
			if errors.Is(err, governance.Forbidden) {
				continue
			}
			return nil, err
		}
		if job.TaskID != "" {
			if err := CheckTask(ctx, tx, agent, job.Plan, job.Occurrence, job.TaskID, false); err != nil {
				if errors.Is(err, governance.Forbidden) {
					continue
				}
				return nil, err
			}
		}
		if job.Active {
			return true, nil
		}
		if job.Instance != "" {
			phase := "claim"
			if !claim {
				phase = "wake"
			}
			if !abgate.Allow(ctx, job.Instance, job.Snapshot, phase, abgate.Batch{Agent: agent, Plan: job.Plan, ID: job.ID, Occurrence: job.Occurrence, Attempt: job.Attempt}) {
				continue
			}
		}
		capacityQuery := "SELECT capacity FROM scheduler_host"
		if claim {
			capacityQuery += " FOR UPDATE"
		}
		if err := tx.QueryRow(ctx, capacityQuery).Scan(&capacity); err != nil {
			return nil, err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM scheduler_batches WHERE state IN ('running','checking') AND expires>clock_timestamp()`).Scan(&total); err != nil {
			return nil, err
		}
		if total >= capacity {
			return nil, nil
		}
		if !claim {
			return true, nil
		}
		var b Batch
		err = tx.QueryRow(ctx, `UPDATE scheduler_batches b SET state=CASE WHEN state='verify' THEN 'checking' ELSE 'running' END,attempt=attempt+1,
 expires=clock_timestamp()+$2*interval '1 second',container_id=$3,container_started=$4 FROM scheduler_plans p
 WHERE b.id=$1 AND b.agent=p.agent AND b.plan=p.plan AND b.attempt+1=$5
 AND b.collaboration_id IS NOT DISTINCT FROM nullif($6,'')::uuid
 RETURNING b.id,b.plan,p.task,b.state,b.scheduled,b.attempt,b.progress,b.operation_ref,b.evidence`, job.ID, l.lease, q.source.container, started, job.Attempt, job.TaskID).Scan(&b.ID, &b.Plan, &b.Task, &b.State, &b.Scheduled, &b.Attempt, &b.Progress, &b.Reference, &b.Evidence)
		return b, err
	}
	return nil, nil
}
