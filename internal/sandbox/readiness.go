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

// Validate the mounted bytes without --load, opening a session, or writing
// derived settings. The runtime takes the same lock exclusively for a turn.
const probeFreehand = `
command -v freehand >/dev/null
python -I -B /opt/freehand-runtime.py --validate "$1" "$2" </etc/zagent-freehand.json
test -f /workspace/.freehand/runtime.lock
flock -sn 9 9</workspace/.freehand/runtime.lock
`

func (f FreehandInstaller) CheckInstalled(ctx context.Context, tx pgx.Tx, agent string, version int64, digest, model string, wake bool) (FreehandState, error) {
	c, err := f.installed(ctx, tx, agent, version, digest, wake)
	if err != nil {
		return FreehandState{}, err
	}
	if !wake && c.State.Status != "running" {
		return FreehandState{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var ready bool
	if f.RPC != "" {
		got, err := f.docker(ctx, "exec", c.ID, "python", "-I", f.runtime(), "--probe").Output()
		ready = err == nil && strings.TrimSpace(string(got)) == digest
	} else {
		cmd := f.docker(ctx, "exec", c.ID, "sh", "-ec", probeFreehand, "probe", model, f.Gateway)
		_, err = verifyConfiguration(cmd, digest, false)
		ready = err == nil
	}
	if StartedAt(ctx, f.Socket, agent, c.ID).IsZero() {
		return FreehandState{}, errors.New("sandbox not running")
	}
	return FreehandState{Running: true, AdapterReady: ready}, nil
}
