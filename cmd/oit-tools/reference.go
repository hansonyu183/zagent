package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/hansonyu183/zagent/internal/abgate"
	"github.com/hansonyu183/zagent/internal/oit"
)

// This private service has no tool dispatch, approval or delivery commands.
func (h host) serveReferences(ctx context.Context) error {
	l, err := abgate.Listen(os.Getenv(oit.ABReferenceSocket))
	if err != nil {
		return err
	}
	defer l.Close()
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveChecks(ctx, l, h.allowReference)
}

func serveChecks[T any](ctx context.Context, l net.Listener, check func(context.Context, T) bool) error {
	closeOnStop := context.AfterFunc(ctx, func() { l.Close() })
	defer closeOnStop()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go checkConnection(ctx, c, check)
	}
}

func checkConnection[T any](ctx context.Context, conn net.Conn, check func(context.Context, T) bool) {
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, oit.ABReferenceTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return
	}
	var q T
	d := json.NewDecoder(io.LimitReader(conn, 4096))
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil {
		return
	}
	json.NewEncoder(conn).Encode(check(ctx, q))
}

func (h host) allowReference(ctx context.Context, q oit.ABReference) bool {
	h.agent = q.Caller.Agent
	if q.Ledger == "" || q.Ledger != q.Caller.Ledger || h.sync(ctx) != nil || !h.validNumber(q.Number) || h.policy(ctx) != "allow" {
		return false
	}
	// CheckOfflineAB also serves dedicated recovery agents. References are
	// restricted to personal agents on both the platform and OIT sides.
	if h.db.QueryRow(ctx, `SELECT 1 FROM gov_agents a JOIN oit_agents o ON o.agent=a.id
 WHERE a.id=$1 AND a.owner_id IS NULL AND o.kind='user'`, h.agent).Scan(nil) != nil {
		return false
	}
	return h.service.CheckOfflineAB(ctx, h.agent, q.Ledger, q.Caller.Operator, q.Number) == oit.ABAllow
}
