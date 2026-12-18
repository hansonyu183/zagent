package employee

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"net/http"

	"github.com/hansonyu183/zagent/integrations/oit/authority"
	"github.com/hansonyu183/zagent/integrations/oit/firstsend"
	"github.com/hansonyu183/zagent/integrations/oit/presence"
)

// AgentEntry is a trusted, ready endpoint for the current employee. It must
// verify each proof, live binding and permissions, and deduplicate before work.
type AgentEntry interface {
	Deliver(ctx context.Context, message firstsend.Message, proof string) (ChannelReceipt, error)
	Read(ctx context.Context, messageID, conversationID, proof string) (ChannelReceipt, error)
}

type ChannelReceipt struct {
	MessageID, ConversationID, State, Reply string
}

type EntryState int

const (
	EntryPending EntryState = iota
	EntrySleeping
	EntryReady
)

var ErrEntryPending = errors.New("employee Agent entry not ready")
var ErrDeliveryUnknown = errors.New("reconcile by original message ID")

// Channel is injected by the trusted host. Probe is local, never a platform
// call. Only a verified live endpoint may be returned. Nil without an error
// means cold. Manage is the separate channel adapter, not a message relay.
type Channel struct {
	DB                      *sql.DB
	MessageKey, PresenceKey ed25519.PrivateKey
	Probe                   func(context.Context, authority.Actor) (AgentEntry, error)
	Manage                  func(context.Context, string, string) (EntryState, error)
}

func (c Channel) entry(h Authority, r *http.Request, p firstsend.Prepared) (AgentEntry, error) {
	agent, err := c.Probe(r.Context(), p.Actor)
	if err != nil || agent != nil {
		return agent, err
	}
	if p.Attempted || c.Manage == nil {
		return nil, ErrEntryPending
	}
	action := func(purpose string) (EntryState, error) {
		proof, err := SignPresence(h, r, purpose, c.PresenceKey)
		if err != nil {
			return EntryPending, err
		}
		return c.Manage(r.Context(), purpose, proof)
	}
	state, err := action(presence.Status)
	if err == nil && state == EntrySleeping {
		state, err = action(presence.Wake)
	}
	if err != nil {
		return nil, err
	}
	if state != EntryReady {
		return nil, ErrEntryPending
	}
	// A cold start may outlive the session or an operator's active state.
	if _, err := h.OnlineActor(r); err != nil {
		return nil, err
	}
	agent, err = c.Probe(r.Context(), p.Actor)
	if err == nil && agent == nil {
		return nil, ErrEntryPending
	}
	return agent, err
}

// Dispatch is an internal Go boundary. Retry with the same request key and
// content. Once attempted, no retry calls Deliver, including after restart.
func (c Channel) Dispatch(r *http.Request, h Authority, input firstsend.Request) (ChannelReceipt, error) {
	if h == nil || c.Probe == nil || len(c.MessageKey) != ed25519.PrivateKeySize || bytes.Equal(c.MessageKey, c.PresenceKey) {
		return ChannelReceipt{}, authority.ErrUnavailable
	}
	p, err := Prepare(h, r, c.DB, input)
	if err != nil {
		return ChannelReceipt{}, err
	}
	ids := ChannelReceipt{MessageID: p.MessageID, ConversationID: p.ConversationID}
	agent, err := c.entry(h, r, p)
	if err != nil {
		return ids, err
	}
	if !p.Attempted {
		proof, err := Sign(h, r, c.DB, c.MessageKey, firstsend.Deliver, p.Message)
		if err != nil {
			return ids, err
		}
		won, err := p.BeginDelivery(r.Context(), c.DB)
		if err != nil {
			return ids, err
		}
		if won {
			receipt, err := agent.Deliver(r.Context(), p.Message, proof)
			if err != nil && !errors.Is(err, ErrDeliveryUnknown) && !errors.Is(err, context.DeadlineExceeded) {
				return ids, err
			}
			if err == nil && receipt.State != "" && receipt.State != "unknown" {
				return ids.checked(receipt)
			}
		}
	}
	read := firstsend.Message{MessageID: p.MessageID, ConversationID: p.ConversationID}
	proof, err := Sign(h, r, c.DB, c.MessageKey, firstsend.Read, read)
	if err != nil {
		return ids, err
	}
	receipt, err := agent.Read(r.Context(), p.MessageID, p.ConversationID, proof)
	if err != nil {
		return ids, err
	}
	return ids.checked(receipt)
}

func (ids ChannelReceipt) checked(got ChannelReceipt) (ChannelReceipt, error) {
	if got.MessageID != ids.MessageID || got.ConversationID != ids.ConversationID {
		return ids, authority.ErrConflict
	}
	switch got.State {
	case "accepted", "running", "waiting_confirmation", "completed", "failed":
		return got, nil
	default:
		return ids, ErrDeliveryUnknown
	}
}
