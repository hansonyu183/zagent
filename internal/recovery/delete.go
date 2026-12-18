package recovery

import (
	"context"

	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

type Impact struct {
	Plans, Batches, Bindings, Dependents, Usage, Archives int
	Confirm                                               string
}

// Historical operations, approvals, audit logs and permanent archives remain
// governed by their own retention policies. Never cascade through identity
// reservations, other Agents or billing history.
func (s *Service) purge(ctx context.Context, action string, q Request) (Impact, error) {
	var i Impact
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, code := sandbox.OwnedID(ctx, s.Socket, q.Agent); code != 404 {
			return Conflict
		}
		var revision string
		if err := tx.QueryRow(ctx, `SELECT a.xmin::text FROM gov_agents a JOIN sandbox_holds h ON a.id=h.agent
 WHERE a.id=$1 AND NOT a.enabled AND h.phase='archived' FOR UPDATE`, q.Agent).Scan(&revision); err != nil {
			return Conflict
		}
		if err := tx.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM scheduler_plans WHERE agent=$1),
 (SELECT count(*) FROM scheduler_batches WHERE agent=$1),
 (SELECT count(*) FROM gov_agents WHERE id=$1 AND channel IS NOT NULL),
 (SELECT count(*) FROM gov_agents WHERE owner_id=$1),
 (SELECT count(*) FROM gov_usage WHERE agent=$1),
 (SELECT count(*) FROM recovery_log WHERE agent=$1)`, q.Agent).Scan(&i.Plans, &i.Batches, &i.Bindings, &i.Dependents, &i.Usage, &i.Archives); err != nil {
			return err
		}
		impact := []any{revision, i}
		if action == "impact" {
			return tx.QueryRow(ctx, `INSERT INTO recovery_confirm(agent,impact) VALUES($1,$2)
 ON CONFLICT(agent) DO UPDATE SET challenge=excluded.challenge,impact=excluded.impact,expires=excluded.expires RETURNING challenge::text`, q.Agent, impact).Scan(&i.Confirm)
		}
		if i.Bindings+i.Dependents+i.Usage != 0 {
			return Conflict
		}
		tag, err := tx.Exec(ctx, `DELETE FROM recovery_confirm WHERE agent=$1 AND challenge::text=$2 AND impact=$3 AND expires>now()`, q.Agent, q.Confirm, impact)
		if err != nil || tag.RowsAffected() != 1 {
			return Conflict
		}
		for _, stmt := range []string{
			"DELETE FROM scheduler_batches WHERE agent=$1", "DELETE FROM scheduler_plans WHERE agent=$1", "DELETE FROM scheduler_agents WHERE agent=$1",
			"DELETE FROM sandbox_schedule WHERE agent=$1", "DELETE FROM gov_models WHERE agent=$1",
			"DELETE FROM gov_assignments WHERE scope='agent:'||$1", "DELETE FROM gov_limits WHERE scope='agent:'||$1",
			"UPDATE tool_library SET installs=installs-$1::text WHERE installs ? $1", "DELETE FROM gov_agents WHERE id=$1",
			"UPDATE sandbox_holds SET phase='deleted' WHERE agent=$1",
		} {
			if _, err = tx.Exec(ctx, stmt, q.Agent); err != nil {
				return err
			}
		}
		return nil
	})
	return i, err
}
