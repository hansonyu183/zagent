package disclosure

import (
	"context"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// EmployeeSource binds HistoryRelease.Source to the authenticated responder on
// the trusted host. Never derive who from a Route, task payload or requester.
// The employee channel still requires Receiver.Read and its signed proof.
func EmployeeSource(platform, history *pgxpool.Pool, who oit.Identity,
	checkSource func(context.Context, freehand.Scope, string, string, string) error,
) freehand.Inbox {
	if platform == nil || history == nil || platform == history || checkSource == nil {
		return freehand.Inbox{}
	}
	return freehand.Inbox{
		DB: history,
		Current: func(ctx context.Context, op, id, conversation string) (freehand.Scope, error) {
			if op != "read" {
				return freehand.Scope{}, governance.Forbidden
			}
			s, err := freehandhost.ResolveSelf(ctx, platform, who)
			if err != nil {
				return freehand.Scope{}, err
			}
			return s, checkSource(ctx, s, op, id, conversation)
		},
		CheckAB: func(ctx context.Context, s freehand.Scope, number string) error {
			return oit.CheckABReference(ctx, oit.Binding{Agent: s.Agent, Identity: who}, s.Ledger, number)
		},
		CheckPayables: firstsend.PayableCheck(oit.CheckPayables),
	}
}
