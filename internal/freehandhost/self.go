package freehandhost

import (
	"context"
	"errors"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/principal"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ResolveSelf resolves an authenticated channel identity on each Inbox.Current call.
// The caller must independently verify message proof and current source access.
func ResolveSelf(ctx context.Context, platform *pgxpool.Pool, id principal.Identity) (freehand.Scope, error) {
	return resolveSelf(platform.QueryRow(ctx, selfQuery, id.Channel, id.Subject), id)
}

const selfQuery = `SELECT id FROM gov_agents WHERE channel=$1 AND subject=$2 AND owner_id IS NULL AND enabled`

func resolveSelf(row pgx.Row, id principal.Identity) (freehand.Scope, error) {
	var agent string
	err := row.Scan(&agent)
	if errors.Is(err, pgx.ErrNoRows) {
		return freehand.Scope{}, governance.Forbidden
	}
	if err != nil {
		return freehand.Scope{}, err
	}
	return freehand.Scope{Channel: id.Channel, Subject: id.Subject, Agent: agent}, nil
}
