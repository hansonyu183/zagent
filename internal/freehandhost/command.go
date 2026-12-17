// Package freehandhost connects a private Inbox to the installed sandbox.
// Only the trusted host holds the platform pool and Docker socket.
package freehandhost

import (
	"context"
	"os"
	"os/exec"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Command supplies Inbox.Command. Current must admit each delivery first.
// No message or private session identifier enters the platform transaction.
func Command(platform *pgxpool.Pool) func(context.Context, string) *exec.Cmd {
	return func(ctx context.Context, agent string) *exec.Cmd {
		host := sandbox.FreehandInstaller{Socket: os.Getenv("ZAGENT_SOCKET"), Image: os.Getenv("ZAGENT_IMAGE")}
		var cmd *exec.Cmd
		err := pgx.BeginFunc(ctx, platform, func(tx pgx.Tx) error {
			value, err := governance.ReadConfiguration(ctx, tx, governance.Target{Agent: agent})
			if err != nil {
				return err
			}
			c := value.(governance.Configuration)
			if c.AppliedVersion == 0 {
				return governance.Conflict
			}
			cmd, err = host.InstalledCommand(ctx, tx, agent, c.AppliedVersion, c.Digest)
			return err
		})
		if err != nil {
			return nil
		}
		return cmd
	}
}
