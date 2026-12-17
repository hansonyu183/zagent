package management

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"time"
)

// A NUL cannot start a JSON receipt key. Each frame contains a fresh challenge.
const watchFrame byte = 0

// ManagerWatch belongs to one serial consumption attempt. Its connected Unix
// stream pins the accepting process even if a successor binds the same path.
type ManagerWatch struct {
	conn net.Conn
	ctx  context.Context
}

// WatchManager never reconnects. Close the watch after releasing or discarding
// the result. Only Consume may authorize release, never this watch alone.
func WatchManager(ctx context.Context) (*ManagerWatch, error) {
	conn, err := dialManager(ctx)
	if err != nil {
		return nil, err
	}
	return &ManagerWatch{conn: conn, ctx: ctx}, nil
}

func (w *ManagerWatch) Close() error { return w.conn.Close() }

// Ready checks the same live peer on every call. An error retires the stream.
func (w *ManagerWatch) Ready() (err error) {
	defer func() {
		if err != nil {
			w.Close()
		}
	}()
	if err = w.ctx.Err(); err != nil {
		return err
	}
	var frame [33]byte
	frame[0] = watchFrame
	if _, err = rand.Read(frame[1:]); err != nil {
		return err
	}
	deadline := time.Now().Add(reconcileTimeout)
	if d, ok := w.ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err = w.conn.SetDeadline(deadline); err != nil {
		return err
	}
	if _, err = w.conn.Write(frame[:]); err != nil {
		return err
	}
	var reply [32]byte
	if _, err = io.ReadFull(w.conn, reply[:]); err != nil {
		return err
	}
	if reply != [32]byte(frame[1:]) {
		return errors.New("invalid manager challenge reply")
	}
	return w.ctx.Err()
}

func serveWatch(conn net.Conn, reader io.Reader) {
	var frame [33]byte
	for {
		if _, err := io.ReadFull(reader, frame[:]); err != nil || frame[0] != watchFrame {
			return
		}
		if _, err := conn.Write(frame[1:]); err != nil {
			return
		}
		// Allow time for source revalidation between checks, but bound idle clients.
		if conn.SetDeadline(time.Now().Add(time.Minute)) != nil {
			return
		}
	}
}
