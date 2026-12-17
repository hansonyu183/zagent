package rpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os/exec"
	"strings"
	"time"

	"github.com/hansonyu183/zagent/internal/sandbox"
)

// Probe observes a host-approved immutable sandbox. Only an explicit created
// or exited state returns cold. Authorization and wake belong to the caller.
// The expected digest comes from the trusted deployment, not the probe.
func Probe(ctx context.Context, socket, agent, containerID, digest string) (running, ready bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	unavailable := errors.New("RPC sandbox unavailable")
	if raw, err := hex.DecodeString(digest); err != nil || len(raw) != sha256.Size {
		return false, false, unavailable
	}
	id, code := sandbox.OwnedID(ctx, socket, agent)
	if code != 200 || id != containerID {
		return false, false, unavailable
	}
	state, err := exec.CommandContext(ctx, "docker", "-H", "unix://"+socket, "inspect", "--type=container", "-f", "{{.State.Status}} {{.State.StartedAt}}", id).Output()
	if err != nil {
		return false, false, unavailable
	}
	status, stamp, _ := strings.Cut(strings.TrimSpace(string(state)), " ")
	switch status {
	case "created", "exited":
		return false, false, nil
	case "running":
	default:
		return false, false, unavailable
	}
	started, _ := time.Parse(time.RFC3339Nano, stamp)
	result, err := sandbox.ProbeRunningRPC(ctx, socket, agent, id, digest, started)
	return result.Running, result.AdapterReady, err
}
