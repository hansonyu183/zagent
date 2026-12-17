// Package rpc connects the trusted Inbox to a running Codex or Pi sandbox.
package rpc

import (
	"context"
	"os/exec"

	"github.com/hansonyu183/zagent/internal/sandbox"
)

// Command supplies Inbox.Command. The trusted host pins an approved RPC
// container, never a channel-provided target. Current still authorizes each use.
func Command(socket, containerID string) func(context.Context, string) *exec.Cmd {
	return func(ctx context.Context, agent string) *exec.Cmd {
		if sandbox.StartedAt(ctx, socket, agent, containerID).IsZero() {
			return nil
		}
		return exec.CommandContext(ctx, "docker", "-H", "unix://"+socket, "exec", "-i", containerID, "python", "-I", "/opt/agent-runtime.py")
	}
}
