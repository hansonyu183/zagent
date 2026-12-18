package management

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"time"

	hostapi "github.com/hansonyu183/zagent/internal/endpoint"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ServeDecisions is separate from tool reconciliation and sandbox lifecycle.
// Only the manager selects the source verifier and employee public key.
func ServeDecisions(ctx context.Context, l net.Listener, db *pgxpool.Pool) error {
	key := os.Getenv("ZAGENT_CONFIRM_PUBLIC_KEY")
	if _, err := proofKey(key); err != nil || key == os.Getenv("ZAGENT_PRESENCE_PUBLIC_KEY") || os.Getenv("ZAGENT_CONFIRM_CURRENT_SOCKET") == "" || os.Getenv("ZAGENT_CONFIRM_SOCKET") == "" {
		return governance.Forbidden
	}
	store := Confirmations{DB: db, Current: currentEvidence}
	return serveFrames(ctx, l, func(ctx context.Context, conn net.Conn) {
		id, proof, ok := hostapi.ReadDecision(conn)
		if ok && store.decide(ctx, id, proof) == nil {
			io.WriteString(conn, "recorded")
		}
	})

}

// One fresh connection per decision. The trusted source must resolve the
// original request and attest current permission, never a cached lookup.
func currentEvidence(ctx context.Context, request string) (OperationEvidence, error) {
	conn, err := hostapi.DialPrivate(ctx, os.Getenv("ZAGENT_CONFIRM_CURRENT_SOCKET"), reconcileTimeout)
	if err != nil {
		return OperationEvidence{}, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err = conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return OperationEvidence{}, err
	}
	if err = json.NewEncoder(conn).Encode(request); err != nil {
		return OperationEvidence{}, err
	}
	raw, err := io.ReadAll(io.LimitReader(conn, 4097))
	var op OperationEvidence
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &op) != nil {
		return OperationEvidence{}, governance.Forbidden
	}
	// Require the exact Go encoding: JSON arrays otherwise silently pad or
	// truncate [32]byte fields, and unknown or duplicate keys would be ignored.
	canonical, err := json.Marshal(op)
	if err != nil || !bytes.Equal(bytes.TrimSpace(raw), canonical) {
		return OperationEvidence{}, governance.Forbidden
	}
	return op, nil
}
