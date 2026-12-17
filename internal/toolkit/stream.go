package toolkit

import (
	"bufio"
	"context"
	"encoding/json"
	"os/exec"

	"github.com/hansonyu183/zagent/internal/sandbox"
)

// RunClient connects a host-selected client in a network-disabled sandbox
// to toolhost via Docker stdio. Only the trusted host chooses the command.
func (l Library) RunClient(ctx context.Context, agent string, argv []string) error {
	if len(argv) == 0 {
		return invalid
	}
	id, code := sandbox.OwnedID(ctx, l.Runtime.Socket, agent)
	if code != 200 {
		return denied
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", append([]string{"-H", "unix://" + l.Runtime.Socket, "exec", "-i", id}, argv...)...)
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
	lines := bufio.NewScanner(out)
	replies := json.NewEncoder(in)
	for lines.Scan() {
		var q struct{ Action, Tool, Input string }
		if json.Unmarshal(lines.Bytes(), &q) != nil {
			err = invalid
			break
		}
		data, e := l.use(ctx, client{sandbox: agent}, q.Action, q.Tool, []byte(q.Input))
		if err = replies.Encode(map[string]any{"code": Code(e), "data": data}); err != nil {
			break
		}
	}
	in.Close()
	if err == nil {
		err = lines.Err()
	}
	if err != nil {
		cancel()
	}
	if cmd.Wait() != nil {
		return unavailable
	}
	return err
}
