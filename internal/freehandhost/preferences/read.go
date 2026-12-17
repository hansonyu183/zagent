// Package preferences projects personal preferences or history locators on the trusted host.
package preferences

import (
	"context"
	"errors"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Host struct {
	Platform, Private *pgxpool.Pool
	History           bool
}

// The manager authenticates the caller. A former binding remains visible
// to administrators, but can never authorize an employee.
func (h Host) partition(ctx context.Context, q request) (oit.Identity, error) {
	if !sandbox.ValidAgentID(q.Target) {
		return oit.Identity{}, governance.Forbidden
	}
	if !q.Admin {
		scope, err := freehandhost.ResolveSelf(ctx, h.Platform, q.Self)
		if err != nil {
			return oit.Identity{}, err
		}
		if scope.Agent != q.Target {
			return oit.Identity{}, governance.Forbidden
		}
		return q.Self, nil
	}
	if q.Self != (oit.Identity{}) {
		return oit.Identity{}, governance.Forbidden
	}
	rows, err := h.Platform.Query(ctx, `SELECT b.ledger,b.operator FROM oit_bindings b
 JOIN oit_agents o USING(agent) JOIN gov_agents a ON a.id=b.agent
 WHERE b.agent=$1 AND o.kind='user' AND a.owner_id IS NULL LIMIT 2`, q.Target)
	if err != nil {
		return oit.Identity{}, err
	}
	id, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[oit.Identity])
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return oit.Identity{}, governance.Forbidden
	case errors.Is(err, pgx.ErrTooManyRows):
		return oit.Identity{}, governance.Conflict
	}
	return id, err
}

func (h Host) read(ctx context.Context, q request) (int64, map[string]string, error) {
	id, err := h.partition(ctx, q)
	if err != nil {
		return 0, nil, err
	}
	// Check private ownership and select the latest revision in one snapshot.
	// Scalar subqueries fail on tied versions instead of picking a winner.
	var other bool
	var version *int64
	var prefs map[string]string
	err = h.Private.QueryRow(ctx, `WITH latest AS (
 SELECT memory_version,preferences FROM freehand_messages
 WHERE ledger=$1 AND operator_id=$2 AND agent=$3 AND preferences IS NOT NULL
 ORDER BY memory_version DESC FETCH FIRST 1 ROW WITH TIES)
 SELECT $4::boolean AND EXISTS (SELECT FROM freehand_messages
   WHERE agent=$3 AND (ledger,operator_id)<>($1,$2)),
 (SELECT memory_version FROM latest),(SELECT preferences FROM latest)`, id.Ledger, id.Operator, q.Target, q.Admin).Scan(&other, &version, &prefs)
	if err != nil {
		return 0, nil, err
	}
	if other {
		return 0, nil, governance.Conflict
	}
	if version == nil {
		return 0, map[string]string{}, nil
	}
	if *version < 1 || !freehand.ValidPreferences(prefs) {
		return 0, nil, unavailable
	}
	return *version, prefs, nil
}
