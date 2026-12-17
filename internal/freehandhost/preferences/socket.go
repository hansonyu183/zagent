package preferences

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"time"

	"github.com/hansonyu183/zagent/internal/endpoint"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
)

const Socket = "ZAGENT_PREFERENCES_SOCKET"
const timeout = 3 * time.Second

var unavailable = errors.New("personal preferences unavailable")

type request struct {
	Target string
	Self   oit.Identity
	Admin  bool
}

type response struct {
	Code        int
	Version     int64
	Preferences map[string]string
}

// One request per private connection. Neither side forwards raw errors.
func receive(conn net.Conn, dst any) error {
	const limit = 4096
	raw, err := io.ReadAll(io.LimitReader(conn, limit+1))
	if err != nil || len(raw) > limit {
		return unavailable
	}
	return json.Unmarshal(raw, dst)
}

// Read implements management.ReadPreferences. Only the manager may use this socket.
func Read(ctx context.Context, target string, self oit.Identity, admin bool) (int64, map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := endpoint.DialPrivate(ctx, os.Getenv(Socket), timeout)
	if err != nil {
		return 0, nil, unavailable
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	end, _ := ctx.Deadline()
	var r response
	if conn.SetDeadline(end) != nil || json.NewEncoder(conn).Encode(request{target, self, admin}) != nil ||
		conn.(*net.UnixConn).CloseWrite() != nil || receive(conn, &r) != nil || ctx.Err() != nil {
		return 0, nil, unavailable
	}
	switch r.Code {
	case 200:
		return r.Version, r.Preferences, nil
	case 403:
		return 0, nil, governance.Forbidden
	case 409:
		return 0, nil, governance.Conflict
	default:
		return 0, nil, unavailable
	}
}

func (h Host) Serve(ctx context.Context, l net.Listener) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		go h.handle(ctx, conn)
	}
}

func (h Host) handle(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	end, _ := ctx.Deadline()
	var q request
	if conn.SetDeadline(end) != nil || receive(conn, &q) != nil {
		return
	}
	v, p, err := h.read(ctx, q)
	var r response
	switch {
	case err == nil:
		r = response{200, v, p}
	case errors.Is(err, governance.Forbidden):
		r.Code = 403
	case errors.Is(err, governance.Conflict):
		r.Code = 409
	default:
		return
	}
	json.NewEncoder(conn).Encode(r)
}
