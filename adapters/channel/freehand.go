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
	"github.com/hansonyu183/zagent/internal/scheduler"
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

func (h Freehand[M, R]) host() local.Host {
	return local.Host{CheckEntry: h.CheckEntry, Receiver: firstsend.Receiver{
		Platform: h.Platform, MessageKey: h.MessageKey, CheckSource: h.CheckSource,
		CheckABReference: oit.CheckABReference,
		Inbox: freehand.Inbox{
			DB: h.Inbox, PersonalMemory: h.PersonalMemory,
			Command:       freehandhost.Command(h.Platform),
			CheckPayables: firstsend.PayableCheck(oit.CheckPayables),
		},
	}}
}

// SyncHistory is a private scheduler entry, never an employee message route.
// The caller supplies the authenticated plan owner and independent content policy.
func (h Freehand[M, R]) SyncHistory(ctx context.Context, who oit.Identity, id int64, attempt int, permit freehand.HistoryPermit) error {
	r, err := h.host().Probe(ctx, who)
	if err != nil {
		return err
	}
	if r == nil {
		return freehand.ErrUnknown
	}
	owner, err := freehandhost.ResolveSelf(ctx, h.Platform, who)
	if err != nil {
		return err
	}
	b := r.Inbox
	b.Current = func(ctx context.Context, purpose, mid, cid string) (freehand.Scope, error) {
		s, err := freehandhost.ResolveSelf(ctx, h.Platform, who)
		if err != nil {
			return freehand.Scope{}, err
		}
		return s, r.CheckSource(ctx, s, purpose, mid, cid)
	}
	b.CheckAB = r.DocumentCheck(who)
	index := freehand.HistoryIndex{Inbox: b, Permit: permit}
	return index.RunBatch(ctx, scheduler.Queue{DB: h.Platform}, owner, id, attempt)
}

// Probe takes the authenticated Channel.Probe actor. Only a verified sleeping
// target yields a nil interface without an error. Channel.Manage owns wake.
func (h Freehand[M, R]) Probe(ctx context.Context, ledger, operator string) (Entry[M, R], error) {
	r, err := h.host().Probe(ctx, oit.Identity{Ledger: ledger, Operator: operator})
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
