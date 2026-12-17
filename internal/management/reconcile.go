package management

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5/pgxpool"
)

const reconcileTimeout = 3 * time.Second

// Reconcile reads an existing receipt after rechecking the original operation.
// Only a matching read by the live manager completes reconciliation. Neither
// the receipt nor the connection is evidence of an employee decision.
func (s Confirmations) Reconcile(ctx context.Context, request string) (Confirmation, error) {
	local, err := s.receipt(ctx, request, false)
	if err != nil {
		return Confirmation{}, err
	}
	path := os.Getenv("ZAGENT_CONFIRM_SOCKET")
	// abgate.Listen enforces the private host directory on the server.
	// On the client require the actual socket node of the trusted OS account,
	// not a symlink or another user's listener.
	node, err := os.Lstat(path)
	if err != nil {
		return Confirmation{}, err
	}
	if !filepath.IsAbs(path) || node.Mode()&os.ModeSocket == 0 || node.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return Confirmation{}, errors.New("expected trusted confirmation socket")
	}
	ctx, cancel := context.WithTimeout(ctx, reconcileTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return Confirmation{}, err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err = conn.SetDeadline(deadline); err != nil {
		return Confirmation{}, err
	}
	if err = json.NewEncoder(conn).Encode(request); err != nil {
		return Confirmation{}, err
	}
	var remote Confirmation
	if err = json.NewDecoder(io.LimitReader(conn, 1024)).Decode(&remote); err != nil {
		return Confirmation{}, err
	}
	if remote != local {
		return Confirmation{}, governance.Conflict
	}
	if err = ctx.Err(); err != nil {
		return Confirmation{}, err
	}
	return local, nil
}

// ServeReceipts runs inside zagent on a dedicated private host listener.
// Only the opaque execution key crosses the socket. Never accept a decision.
func ServeReceipts(l net.Listener, db *pgxpool.Pool) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer conn.Close()
			ctx, cancel := context.WithTimeout(context.Background(), reconcileTimeout)
			defer cancel()
			deadline, _ := ctx.Deadline()
			var key string
			if conn.SetDeadline(deadline) != nil || json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&key) != nil {
				return
			}
			var receipt Confirmation
			if db.QueryRow(ctx, `SELECT id::text,state FROM management_confirmations WHERE request_key=$1`, key).Scan(&receipt.ID, &receipt.State) == nil {
				json.NewEncoder(conn).Encode(receipt)
			}
		}()
	}
}
