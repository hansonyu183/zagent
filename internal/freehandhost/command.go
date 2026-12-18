// Package freehandhost connects a private Inbox to the installed sandbox.
// Only the trusted host holds the platform pool and Docker socket.
package freehandhost

import (
	"context"
	"os/exec"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Applied locks the current governance revision and requires a matching
// load receipt on the owned container. Also check installation under the schedule lock.
func Applied(ctx context.Context, tx pgx.Tx, agent string) (governance.Configuration, error) {
	value, err := governance.ReadConfiguration(ctx, tx, governance.Target{Agent: agent})
	if err != nil {
		return governance.Configuration{}, err
	}
	c := value.(governance.Configuration)
	if c.AppliedVersion == 0 {
		return governance.Configuration{}, governance.Conflict
	}
	return c, nil
}

// Command supplies Inbox.Command. Current must admit each delivery first.
// No message or private session identifier enters the platform transaction.
func Command(platform *pgxpool.Pool) func(context.Context, string) *exec.Cmd {
	return command(platform, nil)
}

// HandoffAB is a trusted host call after admission and installation. Pin the
// expected applied revision inside the same transaction that resolves the
// command. Current must independently authenticate the owner on every read.
// The caller owns the operation checkpoint and retains the returned progress.
func HandoffAB(ctx context.Context, platform *pgxpool.Pool, inbox freehand.Inbox, target governance.Configuration, recent []freehand.Message, summaries ...freehand.HistoryCopy) (freehand.HistoryCopy, error) {
	if platform == nil || platform == inbox.DB || target.AppliedVersion == 0 {
		return freehand.HistoryCopy{}, governance.Conflict
	}
	inbox.Command = command(platform, &target)
	return inbox.HandoffAB(ctx, recent, summaries...)
}

func command(platform *pgxpool.Pool, target *governance.Configuration) func(context.Context, string) *exec.Cmd {
	return func(ctx context.Context, agent string) *exec.Cmd {
		var cmd *exec.Cmd
		err := pgx.BeginFunc(ctx, platform, func(tx pgx.Tx) error {
			c, err := Applied(ctx, tx, agent)
			if err != nil {
				return err
			}
			if target != nil && (target.Agent != agent || target.Framework != c.Framework ||
				target.AppliedVersion != c.AppliedVersion || target.Digest != c.Digest) {
				return governance.Conflict
			}
			cmd, err = governance.Deployment(c.Framework).InstalledCommand(ctx, tx, agent, c.AppliedVersion, c.Digest)
			return err
		})
		if err != nil {
			return nil
		}
		return cmd
	}
}
