package endpoint

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const ProofLimit = 2048
const PresenceTimeout = 40 * time.Second

// Only an explicit local probe result can trigger a fresh channel probe.
const (
	Sleeping = "sleeping"
	Pending  = "pending"
	Probe    = "probe"
	Denied   = "denied"
)

var envelope = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]{86}$`)
var unavailable = errors.New("presence unavailable")

func validFrame(action, proof string) bool {
	return (action == "status" || action == "wake") && len(proof) <= ProofLimit && envelope.MatchString(proof)
}

// Manage sends exactly one operation and its proof over a private host socket.
// EOF delimits the request. A truncated or unknown response cannot mean ready.
func Manage(ctx context.Context, action, proof string) (string, error) {
	if !validFrame(action, proof) {
		return "", unavailable
	}
	result, err := exchange(ctx, "ZAGENT_PRESENCE_SOCKET", action+" "+proof)
	switch result {
	case Sleeping, Pending, Probe, Denied:
		return result, err
	}
	return "", unavailable
}

// DialPrivate restricts requests to Unix sockets owned by this trusted account.
func DialPrivate(ctx context.Context, path string, timeout time.Duration) (net.Conn, error) {
	// toolgate.Listen checks the private directory at bind time. Check the actual socket here.
	node, err := os.Lstat(path)
	if err != nil || !filepath.IsAbs(path) || node.Mode()&os.ModeSocket == 0 || node.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, unavailable
	}
	return (&net.Dialer{Timeout: timeout}).DialContext(ctx, "unix", path)
}

func exchange(ctx context.Context, env, frame string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, PresenceTimeout)
	defer cancel()
	conn, err := DialPrivate(ctx, os.Getenv(env), PresenceTimeout)
	if err != nil {
		return "", unavailable
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	end, _ := ctx.Deadline()
	if conn.SetDeadline(end) != nil {
		return "", unavailable
	}
	if _, err = io.WriteString(conn, frame); err != nil || conn.(*net.UnixConn).CloseWrite() != nil {
		return "", unavailable
	}
	raw, err := io.ReadAll(io.LimitReader(conn, 16))
	if err != nil || ctx.Err() != nil {
		return "", unavailable
	}
	return string(raw), nil
}

// ReadPresence accepts one bounded frame, never a forwarded HTTP request.
func ReadPresence(r io.Reader) (string, string, bool) {
	raw, err := io.ReadAll(io.LimitReader(r, int64(ProofLimit+len("status ")+1)))
	action, proof, ok := strings.Cut(string(raw), " ")
	return action, proof, err == nil && ok && validFrame(action, proof)
}
