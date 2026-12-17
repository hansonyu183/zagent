package toolkit

import (
	"context"
	"embed"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"io"
	"os/exec"
	"strings"
	"time"
)

//go:embed packages/*/*
var packages embed.FS

type Install struct {
	Mode      string `json:"mode"`
	Version   string `json:"version"`
	Previous  string `json:"previous,omitempty"`
	Locked    bool   `json:"locked"`
	Enabled   bool   `json:"enabled"`
	Granted   bool   `json:"granted"`
	Container string `json:"container"`
}
type Runtime struct{ Socket, Image string }

func (rt Runtime) docker(ctx context.Context, input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", append([]string{"-H", "unix://" + rt.Socket}, args...)...)
	cmd.Stdin = strings.NewReader(input)
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return "", unavailable
	}
	out, err := io.ReadAll(io.LimitReader(pipe, 1024))
	if err != nil || len(out) == 1024 {
		cancel()
	}
	if cmd.Wait() != nil || err != nil || len(out) == 1024 {
		return "", unavailable
	}
	return strings.TrimSpace(string(out)), nil
}

func artifact(tool, version string) string { return "/opt/zagent/" + tool + "/" + version }

func (rt Runtime) prepare(ctx context.Context, tool, agent string, i Install, program string) (Install, error) {
	if i.Mode == "sandbox" {
		id, code := sandbox.OwnedID(ctx, rt.Socket, agent)
		if code != 200 {
			return i, unavailable
		}
		i.Container = id
	} else {
		id, err := rt.docker(ctx, "", "run", "-d", "--pull=never", "--label", "com.zagent.tool="+tool,
			"--network=none", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=64", "--memory=128m",
			"--init", "--entrypoint", "sh", rt.Image, "-c", `exec nc -lk -p 9010 -e "$1"`, "sh", artifact(tool, i.Version))
		if err != nil {
			return i, unavailable
		}
		i.Container = id
	}
	_, err := rt.docker(ctx, program, "exec", "-i", i.Container, "sh", "-ec", `mkdir -p "${1%/*}"; cat > "$1.new"; chmod 755 "$1.new"; mv -f "$1.new" "$1"`, "sh", artifact(tool, i.Version))
	if err != nil {
		return i, dependency
	}
	if _, err = rt.execute(ctx, tool, i, "health"); err != nil {
		return i, dependency
	}
	return i, nil
}

func (rt Runtime) execute(ctx context.Context, tool string, i Install, data string) (string, error) {
	args := []string{"exec", "-i", i.Container}
	if i.Mode == "sandbox" {
		args = append(args, artifact(tool, i.Version))
	} else {
		args = append(args, "nc", "-w", "3", "127.0.0.1", "9010")
	}
	out, err := rt.docker(ctx, data+"\n", args...)
	version, result, ok := strings.Cut(out, " ")
	if err != nil || !ok || version != i.Version || result == "" {
		return "", dependency
	}
	return result, nil
}

func (rt Runtime) remove(ctx context.Context, tool string, i Install) error {
	if i.Mode == "sandbox" {
		_, err := rt.docker(ctx, "", "exec", i.Container, "rm", "-f", artifact(tool, i.Version))
		return err
	}
	_, err := rt.docker(ctx, "", "rm", "-fv", i.Container)
	return err
}
