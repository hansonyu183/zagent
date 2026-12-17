package management

import (
	"bufio"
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
	ctx, cancel := context.WithTimeout(ctx, reconcileTimeout)
	defer cancel()
	conn, err := dialManager(ctx)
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

func dialManager(ctx context.Context) (net.Conn, error) {
	path := os.Getenv("ZAGENT_CONFIRM_SOCKET")
	// abgate.Listen enforces the private host directory on the server.
	// On the client require the actual socket node of the trusted OS account,
	// not a symlink or another user's listener.
	node, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) || node.Mode()&os.ModeSocket == 0 || node.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errors.New("expected trusted confirmation socket")
	}
	return (&net.Dialer{Timeout: reconcileTimeout}).DialContext(ctx, "unix", path)
}

// ServeReceipts handles read-only reconciliation and lifecycle checks on
// zagent's private listener. Neither operation accepts employee decisions.
func ServeReceipts(lifetime context.Context, l net.Listener, db *pgxpool.Pool) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer conn.Close()
			stop := context.AfterFunc(lifetime, func() { conn.Close() })
			defer stop()
			if conn.SetDeadline(time.Now().Add(reconcileTimeout)) != nil {
				return
			}
			reader := bufio.NewReader(conn)
			prefix, err := reader.Peek(1)
			if err != nil {
				return
			}
			if prefix[0] == watchFrame {
				serveWatch(conn, reader)
				return
			}
			ctx, cancel := context.WithTimeout(lifetime, reconcileTimeout)
			defer cancel()
			var key string
			if json.NewDecoder(io.LimitReader(reader, 4096)).Decode(&key) != nil {
				return
			}
			var receipt Confirmation
			if db.QueryRow(ctx, `SELECT id::text,state FROM management_confirmations WHERE request_key=$1`, key).Scan(&receipt.ID, &receipt.State) == nil {
				json.NewEncoder(conn).Encode(receipt)
			}
		}()
	}
}
