// Package dispatch wires the isolated OIT overlay to the private personal host.
package dispatch

import (
	"context"
	"crypto/ed25519"
	"errors"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/freehandhost/local"
	"github.com/hansonyu183/zagent/internal/management"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Only the synthetic employee's plain text conversation is in scope.
func personal(_ context.Context, s freehand.Scope) error {
	if s != (freehand.Scope{Ledger: "trial", Operator: "worker", Agent: "alice"}) {
		return errors.New("unexpected scope")
	}
	return nil
}

type Host struct {
	local local.Host
	Calls int
}

func Open(ctx context.Context, platform, inbox *pgxpool.Pool, key ed25519.PublicKey, active func(context.Context, string, string) error) (*Host, error) {
	if _, err := inbox.Exec(ctx, freehand.Schema); err != nil {
		return nil, err
	}
	h := &Host{}
	h.local = local.Host{CheckEntry: personal, Receiver: firstsend.Receiver{
		Platform: platform, MessageKey: key,
		CheckSource: func(ctx context.Context, s freehand.Scope, _, _, _ string) error {
			return active(ctx, s.Ledger, s.Operator)
		},
		Inbox: freehand.Inbox{DB: inbox, Command: freehandhost.Command(platform), Observe: func(_ freehand.Scope, _, _ string, p freehand.Progress) {
			if p.Type == "model_call" {
				h.Calls++
			}
		}},
	}}
	return h, nil
}

func (h *Host) Probe(ctx context.Context, ledger, operator string) (*firstsend.Receiver, error) {
	return h.local.Probe(ctx, oit.Identity{Ledger: ledger, Operator: operator})
}

func Manage(ctx context.Context, platform *pgxpool.Pool, action, proof string) (running, ready bool, err error) {
	s, err := management.Presence(ctx, platform, action, proof)
	return s.Running, s.AdapterReady, err
}
