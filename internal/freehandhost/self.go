package freehandhost

import (
	"context"
	"errors"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ResolveSelf resolves an authenticated OIT identity on each Inbox.Current call.
// The caller must independently verify message proof and current source access.
func ResolveSelf(ctx context.Context, platform *pgxpool.Pool, id oit.Identity) (freehand.Scope, error) {
	return resolveSelf(platform.QueryRow(ctx, selfQuery, id.Ledger, id.Operator), id)
}

const selfQuery = `SELECT b.agent FROM oit_bindings b
 JOIN oit_agents o USING(agent) JOIN gov_agents a ON a.id=b.agent
 WHERE b.ledger=$1 AND b.operator=$2 AND b.state='active'
 AND o.kind='user' AND a.owner_id IS NULL AND a.enabled`

func resolveSelf(row pgx.Row, id oit.Identity) (freehand.Scope, error) {
	var agent string
	err := row.Scan(&agent)
	if errors.Is(err, pgx.ErrNoRows) {
		return freehand.Scope{}, governance.Forbidden
	}
	if err != nil {
		return freehand.Scope{}, err
	}
	return freehand.Scope{Ledger: id.Ledger, Operator: id.Operator, Agent: agent}, nil
}
