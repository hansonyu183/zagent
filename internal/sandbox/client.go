package sandbox

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
)

// ServeClient binds a trusted host command to an already verified immutable
// container ID. The client speaks one JSON request and response per line.
func ServeClient(ctx context.Context, socket, id string, argv []string, handle func([]byte) (any, error)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", append([]string{"-H", "unix://" + socket, "exec", "-i", id}, argv...)...)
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
		reply, e := handle(lines.Bytes())
		if e != nil {
			err = e
			break
		}
		if err = replies.Encode(reply); err != nil {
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
		return errors.New("sandbox client failed")
	}
	return err
}
