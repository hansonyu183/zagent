package channel

import (
	"context"
	"crypto/ed25519"
	"encoding/json"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/freehandhost/local"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Freehand is configured by the trusted channel host, never by message data.
// M and R are oit-go's private firstsend.Message and ChannelReceipt.
type Freehand[M any, R receipt] struct {
	Platform, Inbox *pgxpool.Pool
	MessageKey      ed25519.PublicKey
	PersonalMemory  bool
	CheckEntry      func(context.Context, freehand.Scope) error
	CheckSource     func(context.Context, freehand.Scope, string, string, string) error
}

type receipt interface {
	~struct{ MessageID, ConversationID, State, Reply string }
}

// Entry exposes neither the receiver nor its pools. Never cache a probe result.
type Entry[M, R any] interface {
	Deliver(context.Context, M, string) (R, error)
	Read(context.Context, string, string, string) (R, error)
}

// Probe takes the authenticated Channel.Probe actor. Only a verified sleeping
// target yields a nil interface without an error. Channel.Manage owns wake.
func (h Freehand[M, R]) Probe(ctx context.Context, ledger, operator string) (Entry[M, R], error) {
	host := local.Host{CheckEntry: h.CheckEntry, Receiver: firstsend.Receiver{
		Platform: h.Platform, MessageKey: h.MessageKey, CheckSource: h.CheckSource,
		CheckABReference: oit.CheckABReference,
		Inbox: freehand.Inbox{
			DB: h.Inbox, PersonalMemory: h.PersonalMemory,
			Command:       freehandhost.Command(h.Platform),
			CheckPayables: firstsend.PayableCheck(oit.CheckPayables),
		},
	}}
	r, err := host.Probe(ctx, oit.Identity{Ledger: ledger, Operator: operator})
	if r == nil {
		return nil, err
	}
	return entry[M, R]{r}, nil
}

type entry[M any, R receipt] struct{ target *firstsend.Receiver }

func (e entry[M, R]) Deliver(ctx context.Context, m M, proof string) (R, error) {
	raw, err := json.Marshal(m)
	if err == nil {
		err = e.target.DeliverPrepared(ctx, raw, proof)
		if err == freehand.ErrUnknown {
			// Dispatch signs one fresh Read. Never retry execution or clear a pending claim.
			return R{State: "unknown"}, nil
		}
	}
	// Empty state asks Dispatch for a separate signed read under current policy.
	return R{}, err
}

func (e entry[M, R]) Read(ctx context.Context, id, conversation, proof string) (R, error) {
	reply, err := e.target.Read(ctx, id, conversation, proof)
	if err != nil {
		return R{}, err
	}
	return R{MessageID: id, ConversationID: conversation, State: "completed", Reply: reply}, nil
}
