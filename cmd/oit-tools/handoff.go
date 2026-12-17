package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"time"
)

// Only the trusted launcher inherits the other end of this socketpair.
// The sandbox sees neither side of this protocol.
type abHandoff struct {
	conn   net.Conn
	reader *bufio.Reader
}

func inheritedHandoff() (*abHandoff, error) {
	file := os.NewFile(3, "ab-handoff")
	if file == nil {
		return nil, errors.New("missing handoff")
	}
	defer file.Close()
	conn, err := net.FileConn(file)
	if err != nil {
		return nil, err
	}
	if conn.LocalAddr().Network() != "unix" {
		conn.Close()
		return nil, errors.New("expected Unix stream")
	}
	return &abHandoff{conn, bufio.NewReader(conn)}, nil
}

// One serial sandbox call stays on the stack while its own host is notified.
// A wake-up never supplies the key used for consumption, nor proves approval.
func (link *abHandoff) finish(ctx context.Context, h *host, key string, registered bool, send sendReply) error {
	unavailable := reply{State: "unavailable"}
	deadline, _ := ctx.Deadline()
	if err := link.conn.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		return err
	}
	state := "confirm"
	if !registered {
		state = "unavailable"
	}
	if err := json.NewEncoder(link.conn).Encode(map[string]string{"state": state, "key": key}); err != nil {
		return err
	}
	if !registered {
		return send(unavailable)
	}
	if err := link.conn.SetReadDeadline(deadline); err != nil {
		return err
	}
	line, err := link.reader.ReadSlice('\n')
	if err != nil {
		if e := send(reply{State: "confirm"}); e != nil {
			return e
		}
		return err
	}
	var response struct{ Action, Key string }
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if d.Decode(&response) != nil || d.Decode(new(any)) != io.EOF || response.Key != key || ctx.Err() != nil {
		return send(unavailable)
	}
	switch response.Action {
	case "pause":
		return send(reply{State: "confirm"})
	case "deliver":
		return managementDeliver(h, ctx, key, send)
	default:
		return send(unavailable)
	}
}
