package freehandhost

import (
	"context"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Status checks only the local sandbox and adapter for an authenticated
// identity. It never starts the container or renews the idle deadline.
func Status(ctx context.Context, platform *pgxpool.Pool, id oit.Identity) (sandbox.FreehandState, error) {
	return inspectSelf(ctx, platform, id, false)
}

// Wake admits the same personal target and refreshes its idle deadline.
// Neither result proves channel reachability or reserves a turn.
func Wake(ctx context.Context, platform *pgxpool.Pool, id oit.Identity) (sandbox.FreehandState, error) {
	return inspectSelf(ctx, platform, id, true)
}

func inspectSelf(ctx context.Context, platform *pgxpool.Pool, id oit.Identity, wake bool) (sandbox.FreehandState, error) {
	var empty sandbox.FreehandState
	tx, err := platform.Begin(ctx)
	if err != nil {
		return empty, err
	}
	// Resolution can refresh a changed desired version. Never persist a status read.
	defer tx.Rollback(context.Background())
	// Hold admission through wake, including concurrent disable and unbind.
	scope, err := resolveSelf(tx.QueryRow(ctx, selfQuery+" FOR NO KEY UPDATE OF a FOR SHARE OF b, o", id.Ledger, id.Operator), id)
	if err != nil {
		return empty, err
	}
	c, err := applied(ctx, tx, scope.Agent)
	if err != nil {
		return empty, err
	}
	state, err := installer().CheckInstalled(ctx, tx, scope.Agent, c.AppliedVersion, c.Digest, c.Model, wake)
	if err != nil {
		return empty, err
	}
	if wake {
		if err := tx.Commit(ctx); err != nil {
			return empty, err
		}
	}
	return state, nil
}
