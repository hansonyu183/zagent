package sandbox

import (
	"context"
	"errors"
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
	if !wake {
		switch c.State.Status {
		case "created", "exited":
			return FreehandState{}, nil
		case "running":
		default:
			return FreehandState{}, errors.New("sandbox unavailable")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := f.docker(ctx, "exec", c.ID, "sh", "-ec", probeFreehand, "probe", model, f.Gateway)
	_, err = verifyConfiguration(cmd, digest, false)
	if StartedAt(ctx, f.Socket, agent, c.ID).IsZero() {
		return FreehandState{}, errors.New("sandbox not running")
	}
	return FreehandState{Running: true, AdapterReady: err == nil}, nil
}
