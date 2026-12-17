//go:build !collaboration

package scheduler

import (
	"context"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5"
)

// An ordinary scheduler binary must not admit a marked collaboration batch.
func CheckTask(context.Context, pgx.Tx, string, string, string, string, bool) error {
	return governance.Forbidden
}
