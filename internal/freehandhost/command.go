// Package freehandhost connects a private Inbox to the installed sandbox.
// Only the trusted host holds the platform pool and Docker socket.
package freehandhost

import (
	"context"
	"os/exec"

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
	return func(ctx context.Context, agent string) *exec.Cmd {
		var cmd *exec.Cmd
		err := pgx.BeginFunc(ctx, platform, func(tx pgx.Tx) error {
			c, err := Applied(ctx, tx, agent)
			if err != nil {
				return err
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
