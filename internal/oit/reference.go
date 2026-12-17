package oit

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ABReference is sent only by a trusted host on a fresh private connection.
// The caller comes from authentication, the target from the original message.
type ABReference struct {
	Caller         Binding
	Ledger, Number string
}

const (
	ABReferenceSocket  = "ZAGENT_AB_REFERENCE_SOCKET"
	ABReferenceTimeout = 8 * time.Second
)

// CheckABReference permits only this source use. It never returns a receipt
// and must be called again on each delivery, retry or read.
func CheckABReference(ctx context.Context, caller Binding, ledger, number string) error {
	return checkReference(ctx, ABReferenceSocket, ABReference{caller, ledger, number})
}

const PayablesSocket = "ZAGENT_PAYABLES_SOCKET"

// CheckPayables checks current non-export access only, never row visibility.
func CheckPayables(ctx context.Context, caller Binding) error {
	return checkReference(ctx, PayablesSocket, caller)
}

func checkReference(ctx context.Context, socket string, request any) error {
	path := os.Getenv(socket)
	node, err := os.Lstat(path)
	if err != nil || !filepath.IsAbs(path) || node.Mode()&os.ModeSocket == 0 || node.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return ErrDenied
	}
	ctx, cancel := context.WithTimeout(ctx, ABReferenceTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return ErrDenied
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil || json.NewEncoder(conn).Encode(request) != nil {
		return ErrDenied
	}
	var allow bool
	if json.NewDecoder(conn).Decode(&allow) != nil || !allow || ctx.Err() != nil {
		return ErrDenied
	}
	return nil
}
