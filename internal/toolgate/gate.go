// Package toolgate performs one synchronous check over a private host socket.
// No tool secrets, sessions or business results cross the socket.
package toolgate

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Batch identifies one upcoming claim, including the post-recovery fence.
type Batch struct {
	Agent, Plan, Occurrence string
	ID, Attempt             int64
}

type request struct {
	Batch
	Instance, Snapshot, Phase string
	Nonce                     [32]byte
}

type reply struct {
	Request  request
	Decision string
}

const timeout = 8 * time.Second

func private(path string) bool {
	info, err := os.Lstat(filepath.Dir(path))
	return filepath.IsAbs(path) && err == nil && info.IsDir() && info.Mode().Perm()&0077 == 0 && info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

// Allow creates a new connection and challenge even for an identical retry.
func Allow(ctx context.Context, instance, snapshot, phase string, b Batch) bool {
	path := os.Getenv("ZAGENT_TOOL_GATE_SOCKET")
	if !private(path) {
		return false
	}
	q := request{Batch: b, Instance: instance, Snapshot: snapshot, Phase: phase}
	if _, err := rand.Read(q.Nonce[:]); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return false
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil || json.NewEncoder(conn).Encode(q) != nil {
		return false
	}
	var r reply
	return json.NewDecoder(conn).Decode(&r) == nil && r.Request == q && r.Decision == "allow" && ctx.Err() == nil
}

// Listen requires a private directory owned by the trusted host account.
func Listen(path string) (net.Listener, error) {
	if !private(path) {
		return nil, errors.New("private tool socket directory required")
	}
	return net.Listen("unix", path)
}
