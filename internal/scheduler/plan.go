package scheduler

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

var repeat = regexp.MustCompile(`^每([1-9][0-9]{0,5})(秒|分钟|小时)\s*(.+)$`)
var daily = regexp.MustCompile(`^每天([01][0-9]|2[0-3]):([0-5][0-9])\s*(.+)$`)

// Natural schedules are deliberately narrow. Reject ambiguous text instead of guessing.
func (q *Request) parse(now time.Time) error {
	if q.Text != "" {
		if q.Task != "" || q.Kind != "" || q.At != nil || q.Period != 0 {
			return invalid
		}
		if m := repeat.FindStringSubmatch(q.Text); m != nil {
			n, _ := strconv.Atoi(m[1])
			q.Period = n * map[string]int{"秒": 1, "分钟": 60, "小时": 3600}[m[2]]
			t := now.Add(time.Duration(q.Period) * time.Second)
			q.At, q.Task = &t, m[3]
		} else if m := daily.FindStringSubmatch(q.Text); m != nil {
			hour, _ := strconv.Atoi(m[1])
			minute, _ := strconv.Atoi(m[2])
			local := now.In(time.FixedZone("CST", 8*3600))
			t := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, local.Location())
			if !t.After(now) {
				t = t.AddDate(0, 0, 1)
			}
			q.At, q.Task, q.Period = &t, m[3], 86400
		} else {
			return invalid
		}
	}
	if !sandbox.ValidAgentID(q.Plan) || strings.TrimSpace(q.Task) == "" || q.Period < 0 || q.Period > 2147483647 {
		return invalid
	}
	if q.Priority == "" {
		q.Priority = "normal"
		if q.At != nil || q.Period > 0 {
			q.Priority = "background"
		}
	}
	switch q.Kind {
	case "":
		q.Kind = "time"
		if q.At == nil {
			q.At = &now
		}
	case "event", "condition":
		if q.At != nil || q.Period != 0 {
			return invalid
		}
	default:
		return invalid
	}
	return nil
}

func plan(ctx context.Context, tx pgx.Tx, agent string, q Request) error {
	if err := q.parse(time.Now()); err != nil {
		return err
	}
	priority, ok := map[string]int{"urgent": 0, "interactive": 1, "normal": 2, "background": 3}[q.Priority]
	if !ok {
		return invalid
	}
	if err := Allowed(ctx, tx, agent, q.Resource); err != nil {
		return err
	}
	// A quarantined plan still owns its signal keys. Only Reconcile can restore it.
	tag, err := tx.Exec(ctx, `INSERT INTO scheduler_plans(agent,plan,task,resource,priority,trigger_kind,next_at,period_seconds,time_target)
 SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9
 WHERE NOT EXISTS(SELECT FROM recovery_plans WHERE agent=$1 AND plan=$2 AND released_at IS NULL)
 ON CONFLICT DO NOTHING`, agent, q.Plan, q.Task, q.Resource, priority, q.Kind, q.At, q.Period, q.target)
	return changed(tag, err)
}

// Advance the cursor in the same transaction as the inserts. Chunk a large
// backlog without coalescing occurrences or skipping the end of an outage.
func (s Queue) materialize(ctx context.Context, tx pgx.Tx, agent string) error {
	rows, err := tx.Query(ctx, `WITH due AS (
 SELECT created_order,plan,next_at,period_seconds,time_target,CASE WHEN period_seconds=0 THEN 0
 ELSE least(999,floor(extract(epoch FROM now()-next_at)/period_seconds))::int END AS last
 FROM scheduler_plans p WHERE agent=$1 AND NOT cancelled AND next_at<=now() AND (time_target IS NULL OR $2)
 AND NOT EXISTS(SELECT FROM scheduler_ab_scope g WHERE (g.agent,g.plan)=(p.agent,p.plan))
 ), times AS (
 SELECT created_order,plan,next_at+i*period_seconds::bigint*interval '1 second' AS t
 FROM due CROSS JOIN LATERAL generate_series(0,last) i
 ), added AS (
 INSERT INTO scheduler_batches(agent,plan,occurrence,scheduled,available)
 SELECT $1,plan,extract(epoch FROM t)::text,t,t FROM times ORDER BY t,created_order RETURNING plan,occurrence
 ), advanced AS (
 UPDATE scheduler_plans p SET next_at=CASE WHEN d.period_seconds>0 THEN
 d.next_at+(d.last+1)*d.period_seconds::bigint*interval '1 second' END
 FROM due d WHERE p.agent=$1 AND p.plan=d.plan)
 SELECT plan,occurrence FROM added JOIN due USING(plan) WHERE time_target IS NOT NULL`, agent, s.RegisterTime != nil)
	if err != nil {
		return err
	}
	type occurrence struct{ Plan, Key string }
	jobs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[occurrence])
	if err != nil {
		return err
	}
	for _, job := range jobs {
		id, err := s.RegisterTime(ctx, tx, agent, job.Plan, job.Key)
		if err != nil {
			return err
		}
		if err := checkBinding(ctx, tx, agent, job.Plan, job.Key, id); err != nil {
			return err
		}
	}
	return nil
}

// SignalTask is for trusted hosts only. register must bind the new occurrence
// in tx and return its task UUID. The queue owns commit and rollback.
func (s Queue) SignalTask(ctx context.Context, agent, plan, event string, register func(pgx.Tx) (string, error)) error {
	if register == nil {
		return invalid
	}
	_, err := s.run(ctx, agent, true, Request{Action: "signal", Kind: "event", Plan: plan, Event: event, register: register})
	return err
}

func signal(ctx context.Context, tx pgx.Tx, agent string, q Request) error {
	if q.Event == "" || (q.Kind != "event" && q.Kind != "condition") {
		return invalid
	}
	if q.Kind == "condition" && !q.Met {
		return nil
	}
	tag, err := tx.Exec(ctx, `INSERT INTO scheduler_batches(agent,plan,occurrence,scheduled,available)
 SELECT agent,plan,$3,now(),now() FROM scheduler_plans
 WHERE agent=$1 AND plan=$2 AND trigger_kind=$4 AND NOT cancelled AND NOT EXISTS(SELECT FROM scheduler_ab_scope WHERE agent=$1 AND plan=$2) ON CONFLICT DO NOTHING`, agent, q.Plan, q.Event, q.Kind)
	if err := changed(tag, err); err != nil || q.register == nil {
		return err
	}
	if err := Allowed(ctx, tx, agent, Permission); err != nil {
		return err
	}
	var resource string
	if err := tx.QueryRow(ctx, "SELECT resource FROM scheduler_plans WHERE agent=$1 AND plan=$2", agent, q.Plan).Scan(&resource); err != nil {
		return err
	}
	if resource != Permission {
		if err := Allowed(ctx, tx, agent, resource); err != nil {
			return err
		}
	}
	id, err := q.register(tx)
	if err != nil {
		return err
	}
	return checkBinding(ctx, tx, agent, q.Plan, q.Event, id)
}

func checkBinding(ctx context.Context, tx pgx.Tx, agent, plan, occurrence, id string) error {
	// A missing binding would otherwise be claimable as an ordinary batch.
	var bound bool
	if err := tx.QueryRow(ctx, `SELECT collaboration_id::text IS NOT DISTINCT FROM $4
 FROM scheduler_batches WHERE agent=$1 AND plan=$2 AND occurrence=$3`, agent, plan, occurrence, id).Scan(&bound); err != nil {
		return err
	}
	if !bound {
		return conflict
	}
	return nil
}
