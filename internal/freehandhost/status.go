package freehandhost

import (
	"context"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Status checks only the local sandbox and adapter for an authenticated
// identity. It never starts the container or renews the idle deadline.
func Status(ctx context.Context, platform *pgxpool.Pool, id oit.Identity) (sandbox.FreehandState, error) {
	_, state, err := LocalStatus(ctx, platform, id)
	return state, err
}

// LocalStatus binds the observation to the exact identity and Agent checked
// under the same transaction. It does not establish Inbox availability.
func LocalStatus(ctx context.Context, platform *pgxpool.Pool, id oit.Identity) (freehand.Scope, sandbox.FreehandState, error) {
	return inspectSelf(ctx, platform, id, false)
}

// Wake admits the same personal target and refreshes its idle deadline.
// Neither result proves channel reachability or reserves a turn.
func Wake(ctx context.Context, platform *pgxpool.Pool, id oit.Identity) (sandbox.FreehandState, error) {
	_, state, err := inspectSelf(ctx, platform, id, true)
	return state, err
}

func inspectSelf(ctx context.Context, platform *pgxpool.Pool, id oit.Identity, wake bool) (freehand.Scope, sandbox.FreehandState, error) {
	var empty sandbox.FreehandState
	tx, err := platform.Begin(ctx)
	if err != nil {
		return freehand.Scope{}, empty, err
	}
	// Resolution can refresh a changed desired version. Never persist a status read.
	defer tx.Rollback(context.Background())
	// Hold admission through wake, including concurrent disable and unbind.
	scope, err := resolveSelf(tx.QueryRow(ctx, selfQuery+" FOR NO KEY UPDATE OF a FOR SHARE OF b, o", id.Ledger, id.Operator), id)
	if err != nil {
		return freehand.Scope{}, empty, err
	}
	c, err := governance.Applied(ctx, tx, scope.Agent)
	if err != nil {
		return freehand.Scope{}, empty, err
	}
	state, err := governance.Deployment(c.Framework).CheckInstalled(ctx, tx, scope.Agent, c.AppliedVersion, c.Digest, c.Model, wake)
	if err != nil {
		return freehand.Scope{}, empty, err
	}
	if wake {
		if err := tx.Commit(ctx); err != nil {
			return freehand.Scope{}, empty, err
		}
	}
	return scope, state, nil
}
