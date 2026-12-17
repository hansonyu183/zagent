package recovery

import (
	"context"
	"regexp"

	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
)

// Reconcile reads a separately supplied, quiescent authoritative database.
// There is deliberately no fallback to the historical dump. The caller
// must fence the old executor before promotion.
func Reconcile(ctx context.Context, db, current, snapshot, agent, plan string) error {
	if !restoreName.MatchString(db) || current == db || !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(current) || !snapshotID.MatchString(snapshot) || !sandbox.ValidAgentID(agent) || plan != "" && !sandbox.ValidAgentID(plan) {
		return Invalid
	}
	conf, err := pgx.ParseConfig("")
	if err != nil {
		return err
	}
	conf.Database = current
	src, err := pgx.ConnectConfig(ctx, conf)
	if err != nil {
		return err
	}
	defer src.Close(ctx)
	read, err := src.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer read.Rollback(ctx)
	var identity []byte
	if err = read.QueryRow(ctx, `SELECT to_jsonb(a) FROM gov_agents a WHERE id=$1 AND enabled AND
 (ledger IS NULL OR EXISTS(SELECT FROM oit_bindings b WHERE b.agent=a.id AND b.ledger=a.ledger AND b.operator=a.operator AND b.state='active' AND b.is_primary))`, agent).Scan(&identity); err != nil {
		return Conflict
	}
	conf.Database = db
	dst, err := pgx.ConnectConfig(ctx, conf)
	if err != nil {
		return err
	}
	defer dst.Close(ctx)
	return pgx.BeginFunc(ctx, dst, func(tx pgx.Tx) error {
		var checked bool
		err := tx.QueryRow(ctx, `SELECT checked_at IS NOT NULL FROM recovery_identities JOIN recovery_source USING(snapshot)
 WHERE snapshot=$1 AND agent=$2 AND (original->'owner_id',original->'ledger',original->'operator')
 IS NOT DISTINCT FROM ($3::jsonb->'owner_id',$3::jsonb->'ledger',$3::jsonb->'operator') FOR UPDATE`, snapshot, agent, identity).Scan(&checked)
		if err != nil {
			return Conflict
		}
		if plan == "" {
			if checked {
				return Conflict
			}
			tag, err := tx.Exec(ctx, `UPDATE sandbox_holds SET phase='restored' WHERE agent=$1 AND phase='quarantined'`, agent)
			if err != nil || tag.RowsAffected() != 1 {
				return Conflict
			}
			if _, err = tx.Exec(ctx, `UPDATE gov_agents SET department=$2::jsonb->>'department' WHERE id=$1 AND NOT enabled`, agent, identity); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "UPDATE recovery_identities SET checked_at=now() WHERE snapshot=$1 AND agent=$2", snapshot, agent)
			return err
		}
		if !checked {
			return Conflict
		}
		var ok bool
		err = tx.QueryRow(ctx, `SELECT (owner_id,ledger,operator,department) IS NOT DISTINCT FROM
 ($2::jsonb->>'owner_id',$2::jsonb->>'ledger',$2::jsonb->>'operator',$2::jsonb->>'department')
 FROM gov_agents a WHERE id=$1 AND enabled AND
 (ledger IS NULL OR EXISTS(SELECT FROM oit_bindings b WHERE b.agent=a.id AND b.ledger=a.ledger AND b.operator=a.operator AND b.state='active' AND b.is_primary)) FOR UPDATE`, agent, identity).Scan(&ok)
		if err != nil || !ok {
			return Conflict
		}
		return releasePlan(ctx, read, tx, snapshot, agent, plan)
	})
}

func releasePlan(ctx context.Context, read, tx pgx.Tx, snapshot, agent, plan string) error {
	var live, batches []byte
	var resource string
	err := read.QueryRow(ctx, `SELECT to_jsonb(p),resource,coalesce((SELECT jsonb_agg(b) FROM scheduler_batches b
 WHERE b.agent=p.agent AND b.plan=p.plan),'[]') FROM scheduler_plans p
 WHERE agent=$1 AND plan=$2 AND NOT cancelled`, agent, plan).Scan(&live, &resource, &batches)
	if err != nil {
		return Conflict
	}
	for _, source := range []pgx.Tx{read, tx} {
		if scheduler.Allowed(ctx, source, agent, scheduler.Permission) != nil || resource != scheduler.Permission && scheduler.Allowed(ctx, source, agent, resource) != nil {
			return Conflict
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE recovery_plans SET released_at=now()
 WHERE snapshot=$1 AND agent=$2 AND plan=$3 AND released_at IS NULL AND original-'next_at'=$4::jsonb-'next_at'
 AND (original->>'trigger_kind'='time' OR NOT EXISTS(
  SELECT FROM (SELECT id,original->>'occurrence' AS occurrence FROM recovery_batches
    WHERE snapshot=$1 AND agent=$2 AND plan=$3) h
  FULL JOIN jsonb_populate_recordset(NULL::scheduler_batches,$5) b USING(id,occurrence)
  WHERE h.id IS NULL OR b.id IS NULL))`, snapshot, agent, plan, live, batches)
	if err != nil || tag.RowsAffected() != 1 {
		return Conflict
	}
	// An event plan needs the exact deduplication set. For timed plans use the current cursor.
	if _, err = tx.Exec(ctx, `INSERT INTO scheduler_plans OVERRIDING USER VALUE SELECT * FROM jsonb_populate_record(NULL::scheduler_plans,$1)`, live); err != nil {
		return err
	}
	// Preserve IDs for independent business lookup. Fence stale replies with
	// a new attempt. An approval wait cannot be released by an old reply.
	_, err = tx.Exec(ctx, `INSERT INTO scheduler_batches OVERRIDING SYSTEM VALUE
 SELECT b.id,b.agent,b.plan,b.occurrence,b.scheduled,b.available,
 CASE WHEN b.state IN ('done','denied','failed','cancelled') THEN b.state
 WHEN h.original->>'state' IN ('done','denied','failed','cancelled') THEN h.original->>'state'
 WHEN b.state='waiting' THEN 'waiting'
 WHEN b.state='held' THEN 'held'
 WHEN b.state='queued' AND b.attempt=0 AND b.operation_ref='' AND h.original->>'state'='queued' THEN 'queued'
 ELSE 'verify' END,
 greatest(b.attempt,(h.original->>'attempt')::integer)+1,NULL,b.network_count,b.model_count,b.progress,b.operation_ref,b.evidence
 FROM jsonb_populate_recordset(NULL::scheduler_batches,$1) b
 JOIN recovery_batches h ON h.snapshot=$2 AND h.agent=b.agent AND h.plan=b.plan AND h.id=b.id AND h.original->>'occurrence'=b.occurrence
`, batches, snapshot)
	return err
}
