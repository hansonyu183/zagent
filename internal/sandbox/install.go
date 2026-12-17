package sandbox

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"time"

	"github.com/jackc/pgx/v5"
)

// Publication is the host envelope. Only Snapshot crosses into the volume.
type Publication struct {
	AgentID   string          `json:"agentId"`
	Framework string          `json:"framework"`
	Version   int64           `json:"version"`
	Digest    string          `json:"digest"`
	Snapshot  json.RawMessage `json:"snapshot"`
}

type Installation struct {
	AgentID          string `json:"agentId"`
	ContainerID      string `json:"containerId"`
	Image            string `json:"image"`
	Framework        string `json:"framework"`
	InstalledVersion int64  `json:"installedVersion"`
	Digest           string `json:"digest"`
	Model            string `json:"model"`
	FrameworkVersion string `json:"frameworkVersion"`
	Valid            bool   `json:"valid"`
	Loaded           bool   `json:"loaded"`
}

// Image is the immutable local Docker image ID, never a tag supplied by a caller.
type FreehandInstaller struct {
	Socket, Image, Adapter, Gateway, FrameworkVersion string
	RPC                                               string // Empty for Freehand. Otherwise the exact RPC image framework.
}

func (f FreehandInstaller) framework() string {
	if f.RPC != "" {
		return f.RPC
	}
	return "freehand"
}

const rpcRuntime = "/opt/agent-runtime.py"

func (f FreehandInstaller) runtime() string {
	if f.RPC != "" {
		return rpcRuntime
	}
	return "/opt/freehand-runtime.py"
}

type configurationReceipt struct {
	Type, Digest, Model, FrameworkVersion, Framework string
	Valid                                            bool
	Loaded                                           *bool
}

func verifyConfiguration(cmd *exec.Cmd, digest string, load bool) (configurationReceipt, error) {
	var r configurationReceipt
	out, err := cmd.Output()
	if err != nil || json.Unmarshal(out, &r) != nil || r.Type != "configuration" || !r.Valid || r.Loaded == nil || *r.Loaded != load || r.Digest != digest || digest == "" {
		return r, errors.New("runtime configuration not confirmed")
	}
	return r, nil
}

func (f FreehandInstaller) docker(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "docker", append([]string{"-H", "unix://" + f.Socket}, args...)...)
}

//go:embed publish.py
var writer string

// stage waits for the writer's atomic rename, not just Docker startup.
// EOF (including a disconnected host) requests rollback.
func (f FreehandInstaller) stage(ctx context.Context, volume string, raw json.RawMessage, confirm func() error) error {
	// Let the writer finish rollback even if validation is cancelled.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 35*time.Second)
	defer cancel()
	filename := "freehand.json"
	if f.RPC != "" {
		filename = "runtime.json"
	}
	cmd := f.docker(finish, "run", "--rm", "-i", "--pull=never", "--network=none",
		"--cap-drop=ALL", "--security-opt=no-new-privileges", "--read-only", "--user=0:0",
		"--pids-limit=16", "--memory=64m", "--cpus=1", "--mount", "type=volume,src="+volume+",dst="+configDir,
		"--entrypoint=python", f.Image, "-I", "-c", writer, filename)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	if err = json.NewEncoder(in).Encode(raw); err == nil {
		line, _ := bufio.NewReader(out).ReadString('\n')
		if line != "ready\n" {
			err = errors.New("configuration volume unavailable")
		} else if err = confirm(); err == nil {
			_, err = io.WriteString(in, "commit\n")
		}
	}
	in.Close()
	done := cmd.Wait()
	if err != nil {
		return err
	}
	return done
}

// Install is called by the trusted publisher holding the desired revision
// and current governance authorization in tx. Roll back tx on any error.
// This receipt never records or implies appliedVersion.
func (f FreehandInstaller) Install(ctx context.Context, tx pgx.Tx, p Publication, model string) (Installation, error) {
	var empty Installation
	if p.Framework != f.framework() || !ValidAgentID(p.AgentID) || p.Version < 1 || f.FrameworkVersion == "" {
		return empty, errors.New("invalid publication")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	validate := exec.CommandContext(ctx, "python3", "-I", f.Adapter, "--validate", model, f.Gateway)
	validate.Stdin = bytes.NewReader(p.Snapshot)
	if _, err := verifyConfiguration(validate, p.Digest, false); err != nil {
		return empty, err
	}
	if _, code := lockSchedule(ctx, tx, p.AgentID, true); code != 200 {
		return empty, errors.New("sandbox held or unavailable")
	}
	m := newManager(f.Socket, f.Image)
	defer m.client.CloseIdleConnections()
	c, code := m.inspect(ctx, p.AgentID)
	volume, ok := c.volumes(p.AgentID)
	if code != 200 || !ok || volume == "" || imageFramework(c.Config.Labels) != p.Framework || c.Image != f.Image || c.Config.User != "agent" ||
		!c.HostConfig.ReadonlyRootfs || c.HostConfig.NetworkMode != "none" || c.State.Status != "running" {
		return empty, errors.New("untrusted or unavailable runtime sandbox")
	}
	var v struct {
		Driver          string
		Labels, Options map[string]string
	}
	if m.engine(ctx, "GET", "volumes/"+volume, nil, decode(&v)) != 200 || v.Labels[owner] != p.AgentID || v.Driver != "local" || len(v.Options) != 0 {
		return empty, errors.New("untrusted configuration volume")
	}
	var loaded configurationReceipt
	// Reserve the version before exposing any bytes. The caller rolls
	// back the publication transaction on failure.
	tag, err := tx.Exec(ctx, `INSERT INTO sandbox_installations VALUES($1,$2,$3,$4)
 ON CONFLICT(agent) DO UPDATE SET container_id=$2,version=$3,digest=$4
 WHERE sandbox_installations.version<$3 OR (sandbox_installations.version=$3 AND sandbox_installations.digest=$4)`, p.AgentID, c.ID, p.Version, p.Digest)
	if err != nil || tag.RowsAffected() != 1 {
		return empty, errors.New("stale or conflicting installation")
	}
	err = f.stage(ctx, volume, p.Snapshot, func() error {
		var err error
		loaded, err = verifyConfiguration(f.docker(ctx, "exec", c.ID, "python", "-I", f.runtime(), "--load"), p.Digest, true)
		if err != nil || loaded.Framework != f.RPC || loaded.Model != model || loaded.FrameworkVersion != f.FrameworkVersion {
			return errors.New("native runtime load mismatch")
		}
		actual, status := m.inspect(ctx, p.AgentID)
		if status != 200 || actual.ID != c.ID || actual.State.Status != "running" || actual.State.StartedAt != c.State.StartedAt {
			return errors.New("sandbox changed during installation")
		}
		return nil
	})
	if err != nil {
		return empty, err
	}
	return Installation{
		AgentID: p.AgentID, ContainerID: c.ID, Image: c.Image, Framework: p.Framework,
		InstalledVersion: p.Version, Digest: loaded.Digest, Model: loaded.Model,
		FrameworkVersion: loaded.FrameworkVersion, Valid: loaded.Valid, Loaded: *loaded.Loaded,
	}, nil
}

// InstalledCommand pins the runtime to the installation under the same
// schedule lock as rebuild, recovery and wake. Start only after commit.
func (f FreehandInstaller) InstalledCommand(ctx context.Context, tx pgx.Tx, agent string, version int64, digest string) (*exec.Cmd, error) {
	c, err := f.installed(ctx, tx, agent, version, digest, true)
	if err != nil {
		return nil, err
	}
	argv, err := f.pinClient(ctx, c.ID, []string{"python", "-I", f.runtime()})
	if err != nil {
		return nil, err
	}
	return f.docker(ctx, append([]string{"exec", "-i", c.ID}, argv...)...), nil
}

// PrepareClient wakes only a matching installation. Pin both the Docker
// timestamp used for recovery and the boot token checked at exec.
func (f FreehandInstaller) PrepareClient(ctx context.Context, tx pgx.Tx, agent string, version int64, digest, id string, argv []string) ([]string, time.Time, error) {
	c, err := f.installed(ctx, tx, agent, version, digest, true)
	if err != nil {
		return nil, time.Time{}, err
	}
	started := StartedAt(ctx, f.Socket, agent, id)
	if c.ID != id || started.IsZero() {
		return nil, time.Time{}, errors.New("unknown task client boot")
	}
	args, err := f.pinClient(ctx, id, argv)
	return args, started, err
}

// CheckClient requires the same running installation observed by the scheduler.
// Keep the schedule locked until admission commits.
func (f FreehandInstaller) CheckClient(ctx context.Context, tx pgx.Tx, agent string, version int64, digest, id string, started time.Time) error {
	c, err := f.installed(ctx, tx, agent, version, digest, false)
	if err != nil {
		return err
	}
	return c.checkBoot(id, started)
}

func (c container) checkBoot(id string, started time.Time) error {
	if c.ID != id || started.IsZero() || !runningSince(c).Equal(started) {
		return errors.New("client boot changed")
	}
	return nil
}

func (f FreehandInstaller) pinClient(ctx context.Context, id string, argv []string) ([]string, error) {
	// Docker IDs survive a stop. A command delayed after admission must
	// not enter a later boot, including the private installation window.
	const boot = `cat /proc/sys/kernel/random/boot_id; cut -d ' ' -f22 /proc/1/stat`
	generation, err := f.docker(ctx, "exec", id, "sh", "-ec", boot).Output()
	if err != nil {
		return nil, err
	}
	return append([]string{"sh", "-ec", `test "$(` + boot + `)" = "$1" || exit 75; shift; exec "$@"`, "turn", string(bytes.TrimSpace(generation))}, argv...), nil
}

func (f FreehandInstaller) installed(ctx context.Context, tx pgx.Tx, agent string, version int64, digest string, wake bool) (container, error) {
	if _, code := lockExistingSchedule(ctx, tx, agent, true); code != 200 {
		return container{}, errors.New("sandbox held or unavailable")
	}
	m := newManager(f.Socket, f.Image)
	defer m.client.CloseIdleConnections()
	c, code := m.inspect(ctx, agent)
	if code != 200 || c.Image != f.Image || imageFramework(c.Config.Labels) != f.framework() {
		return container{}, errors.New("unexpected installation target")
	}
	if expected, ok := ctx.Value(observedBoot{}).(Observation); ok {
		if expected.version != version || c.checkBoot(expected.id, expected.started) != nil {
			return container{}, errors.New("stale delivery probe")
		}
	}
	tag, err := tx.Exec(ctx, "SELECT 1 FROM sandbox_installations WHERE agent=$1 AND container_id=$2 AND version=$3 AND digest=$4", agent, c.ID, version, digest)
	if err != nil || tag.RowsAffected() != 1 {
		return container{}, errors.New("installation unavailable")
	}
	switch c.State.Status {
	case "created", "exited", "running":
	default:
		return container{}, errors.New("sandbox unavailable")
	}
	if wake {
		if code, err := m.changeScheduled(ctx, tx, agent, c, "wake"); err != nil || code != 204 {
			return container{}, errors.New("wake failed")
		}
	}
	return c, nil
}
