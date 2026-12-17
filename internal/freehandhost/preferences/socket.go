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
const HistorySocket = "ZAGENT_HISTORY_SOCKET"
const timeout = 3 * time.Second

var unavailable = errors.New("personal reader unavailable")

type request struct {
	Target string
	Self   oit.Identity
	Admin  bool
	Term   *string
}

type response struct {
	Code        int
	Version     int64
	Preferences map[string]string
	Hits        []endpoint.HistoryHit
}

// One request per private connection. Neither side forwards raw errors.
func receive(conn net.Conn, dst any, limit int64) error {
	raw, err := io.ReadAll(io.LimitReader(conn, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return unavailable
	}
	return json.Unmarshal(raw, dst)
}

// Read implements management.ReadPreferences. Only the manager may use this socket.
func Read(ctx context.Context, target string, self oit.Identity, admin bool) (int64, map[string]string, error) {
	r, err := exchange(ctx, Socket, request{Target: target, Self: self, Admin: admin}, 4096)
	return r.Version, r.Preferences, err
}

// Search implements management.SearchHistory without access to either database.
func Search(ctx context.Context, target string, self oit.Identity, admin bool, term string) ([]endpoint.HistoryHit, error) {
	r, err := exchange(ctx, HistorySocket, request{Target: target, Self: self, Admin: admin, Term: &term}, 1<<20)
	if err == nil && r.Hits == nil {
		return nil, unavailable
	}
	return r.Hits, err
}

func exchange(ctx context.Context, socket string, q request, limit int64) (response, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := endpoint.DialPrivate(ctx, os.Getenv(socket), timeout)
	if err != nil {
		return response{}, unavailable
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	end, _ := ctx.Deadline()
	var r response
	if conn.SetDeadline(end) != nil || json.NewEncoder(conn).Encode(q) != nil ||
		conn.(*net.UnixConn).CloseWrite() != nil || receive(conn, &r, limit) != nil || ctx.Err() != nil {
		return response{}, unavailable
	}
	switch r.Code {
	case 200:
		return r, nil
	case 403:
		return response{}, governance.Forbidden
	case 409:
		return response{}, governance.Conflict
	default:
		return response{}, unavailable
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
	if conn.SetDeadline(end) != nil || receive(conn, &q, 32<<10) != nil || h.History != (q.Term != nil) {
		return
	}
	var r response
	var err error
	if h.History {
		r.Hits, err = h.search(ctx, q)
	} else {
		r.Version, r.Preferences, err = h.read(ctx, q)
	}
	switch {
	case err == nil:
		r.Code = 200
	case errors.Is(err, governance.Forbidden):
		r.Code = 403
	case errors.Is(err, governance.Conflict):
		r.Code = 409
	default:
		return
	}
	json.NewEncoder(conn).Encode(r)
}
