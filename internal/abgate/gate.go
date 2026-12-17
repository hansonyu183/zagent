// Package abgate performs one synchronous check over a private host socket.
// No tool secrets, sessions or business results cross the socket.
package abgate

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

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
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
	Decision oit.ABDecision
}

const timeout = 8 * time.Second

func private(path string) bool {
	info, err := os.Lstat(filepath.Dir(path))
	return filepath.IsAbs(path) && err == nil && info.IsDir() && info.Mode().Perm()&0077 == 0 && info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

// Allow creates a new connection and challenge even for an identical retry.
func Allow(ctx context.Context, instance, snapshot, phase string, b Batch) bool {
	path := os.Getenv("ZAGENT_AB_SOCKET")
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
	return json.NewDecoder(conn).Decode(&r) == nil && r.Request == q && r.Decision == oit.ABAllow && ctx.Err() == nil
}

// Listen requires a private directory owned by the trusted host account.
func Listen(path string) (net.Listener, error) {
	if !private(path) {
		return nil, errors.New("private AB socket directory required")
	}
	return net.Listen("unix", path)
}

// Serve runs only on the trusted tool side, against the restored database.
// Resolve the target here, never from task text or a sandbox-supplied request.
func Serve(ctx context.Context, l net.Listener, db *pgxpool.Pool, s *oit.Service) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		go check(ctx, conn, db, s)
	}
}

func check(ctx context.Context, conn net.Conn, db *pgxpool.Pool, s *oit.Service) {
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return
	}
	var q request
	if json.NewDecoder(conn).Decode(&q) != nil {
		return
	}
	var ledger, operator, number string
	err := db.QueryRow(ctx, `SELECT t.ledger,t.operator,t.number
 FROM recovery_ab_targets t JOIN recovery_source s USING(instance)
 JOIN recovery_plans p ON (p.snapshot,p.agent,p.plan)=(s.snapshot,t.agent,t.plan)
 JOIN recovery_batches h ON (h.snapshot,h.agent,h.plan,h.id)=(s.snapshot,t.agent,t.plan,t.id)
 WHERE s.instance=$1 AND s.snapshot=$2 AND t.agent=$3 AND t.plan=$4 AND t.id=$5
 AND t.occurrence=$6 AND h.original->>'occurrence'=$6 AND t.attempt=$7
 AND p.original->>'resource'='tool:oit'
 AND (($8='release' AND p.released_at IS NULL)
 OR ($8 IN ('claim','wake') AND p.released_at IS NOT NULL AND EXISTS(
 SELECT FROM scheduler_batches b WHERE (b.agent,b.plan,b.id,b.occurrence)=(t.agent,t.plan,t.id,t.occurrence)
 AND b.attempt+1=t.attempt AND b.state IN ('queued','verify','running','checking'))))
 `, q.Instance, q.Snapshot, q.Agent, q.Plan, q.ID, q.Occurrence, q.Attempt, q.Phase).Scan(&ledger, &operator, &number)
	if err != nil {
		return
	}
	result := s.CheckOfflineAB(ctx, q.Agent, ledger, operator, number)
	json.NewEncoder(conn).Encode(reply{Request: q, Decision: result})
}
