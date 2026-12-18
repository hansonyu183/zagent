// Package channel runs on the trusted channel host, outside the sandbox.
package channel

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/hansonyu183/zagent/internal/endpoint"
)

var (
	ErrDenied      = errors.New("employee presence denied")
	ErrUnconfirmed = errors.New("employee presence unconfirmed")
)

// Manage binds Channel.Manage without importing channel's private EntryState.
// The host supplies fixed absolute paths and the three channel constants.
// Only channel may sign a new wake request or probe the employee entry again.
func Manage[S any](binary, socket string, pending, sleeping, ready S) func(context.Context, string, string) (S, error) {
	return func(ctx context.Context, action, proof string) (S, error) {
		if !filepath.IsAbs(binary) || !filepath.IsAbs(socket) || (action != "status" && action != "wake") || len(proof) > endpoint.ProofLimit {
			return pending, ErrUnconfirmed
		}
		cmd := exec.CommandContext(ctx, binary, action)
		cmd.Env = []string{"ZAGENT_PRESENCE_SOCKET=" + socket}
		cmd.Stdin = strings.NewReader(proof)
		out, err := cmd.Output()
		if ctx.Err() != nil {
			return pending, ctx.Err()
		}
		if err != nil {
			if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 3 && string(out) == endpoint.Denied+"\n" {
				return pending, ErrDenied
			}
			return pending, ErrUnconfirmed
		}
		switch string(out) {
		case endpoint.Sleeping + "\n":
			return sleeping, nil
		case endpoint.Pending + "\n":
			return pending, nil
		case endpoint.Probe + "\n":
			return ready, nil
		}
		return pending, ErrUnconfirmed
	}
}
