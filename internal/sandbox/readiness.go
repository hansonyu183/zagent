package sandbox

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// FreehandState is a point-in-time local observation, not a channel receipt.
type FreehandState struct{ Running, AdapterReady bool }

// Observation stays on the host. Public presence only exposes FreehandState.
type Observation struct {
	FreehandState
	id      string
	started time.Time
	version int64
}

type observedBoot struct{}

// Bind carries the probe through Inbox.Command, whose signature is shared
// with non-channel callers. A stale receiver must never wake another boot.
func (o Observation) Bind(ctx context.Context) context.Context {
	return context.WithValue(ctx, observedBoot{}, o)
}

// Validate the mounted bytes without --load, opening a session, or writing
// derived settings. The runtime takes the same lock exclusively for a turn.
const probeFreehand = `
command -v freehand >/dev/null
python -I -B /opt/freehand-runtime.py --validate "$1" "$2" </etc/zagent-freehand.json
test -f /workspace/.freehand/runtime.lock
flock -sn 9 9</workspace/.freehand/runtime.lock
`

func (f FreehandInstaller) CheckInstalled(ctx context.Context, tx pgx.Tx, agent string, version int64, digest, model string, wake bool) (Observation, error) {
	c, err := f.installed(ctx, tx, agent, version, digest, wake)
	if err != nil {
		return Observation{}, err
	}
	if !wake && c.State.Status != "running" {
		return Observation{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	started := runningSince(c)
	if c.State.Status != "running" {
		started = StartedAt(ctx, f.Socket, agent, c.ID)
	}
	o := Observation{id: c.ID, started: started, version: version}
	if f.RPC != "" {
		o.FreehandState, err = ProbeRunningRPC(ctx, f.Socket, agent, c.ID, digest, started)
		return o, err
	}
	cmd := f.docker(ctx, "exec", c.ID, "sh", "-ec", probeFreehand, "probe", model, f.Gateway)
	_, err = verifyConfiguration(cmd, digest, false)
	if started.IsZero() || !StartedAt(ctx, f.Socket, agent, c.ID).Equal(started) {
		return Observation{}, errors.New("Freehand sandbox changed")
	}
	o.FreehandState = FreehandState{Running: true, AdapterReady: err == nil}
	return o, nil
}

// ProbeRunningRPC checks the same boot before and after the read-only probe.
// The caller must already have resolved the approved running container.
func ProbeRunningRPC(ctx context.Context, socket, agent, id, digest string, started time.Time) (FreehandState, error) {
	if started.IsZero() {
		return FreehandState{}, errors.New("unknown RPC boot")
	}
	host := FreehandInstaller{Socket: socket}
	got, err := host.docker(ctx, "exec", id, "python", "-I", rpcRuntime, "--probe").Output()
	if !StartedAt(ctx, socket, agent, id).Equal(started) {
		return FreehandState{}, errors.New("RPC sandbox changed")
	}
	return FreehandState{Running: true, AdapterReady: err == nil && strings.TrimSpace(string(got)) == digest}, nil
}
