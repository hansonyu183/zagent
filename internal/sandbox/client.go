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
	return ServeClientWithSend(ctx, socket, id, argv, func(line []byte, send func(any) error) error {
		reply, err := handle(line)
		if err != nil {
			return err
		}
		return send(reply)
	})
}

// ServeClientWithSend lets a trusted handler hold resources until its single
// synchronous reply has been written. Neither argument may escape the call.
func ServeClientWithSend(ctx context.Context, socket, id string, argv []string, handle func([]byte, func(any) error) error) error {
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
		if err = handle(lines.Bytes(), replies.Encode); err != nil {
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
