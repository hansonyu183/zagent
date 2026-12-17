package employeehost

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"

	"github.com/hansonyu183/oit-go/authority"
	"github.com/hansonyu183/oit-go/cmd/oit/httpapi"
	"github.com/hansonyu183/zagent/adapters/freehand"
	receiver "github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/integrations/oit"
	"github.com/hansonyu183/zagent/integrations/oit/firstsend"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/freehandhost/local"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The receiver resolves the active personal binding on every operation.
// Never reuse the entry or its scope across probes.
func bindFreehand(deps httpapi.Dependencies, cfg settings, mapping *sql.DB, platform, inbox *pgxpool.Pool) (Dispatch, error) {
	msg := ed25519.NewKeyFromSeed(cfg.MessageSeed)
	presence := ed25519.NewKeyFromSeed(cfg.PresenceSeed)
	if !msg.Public().(ed25519.PublicKey).Equal(cfg.MessagePublicKey) || msg.Equal(presence) {
		return nil, authority.ErrUnavailable
	}
	c := employee.Channel{DB: mapping, MessageKey: msg, PresenceKey: presence}
	c.Probe = func(ctx context.Context, actor authority.Actor) (employee.AgentEntry, error) {
		host := local.Host{
			CheckEntry: func(ctx context.Context, s freehand.Scope) error {
				if s.Ledger != string(actor.Ledger) || s.Operator != string(actor.Operator) || s.Agent == "" {
					return authority.ErrForbidden
				}
				return deps.Authenticator.RequireActive(ctx, actor)
			},
			// Local Probe checks the same scope and CheckEntry immediately before CheckSource.
			Receiver: receiver.Receiver{Platform: platform, MessageKey: cfg.MessagePublicKey,
				CheckABReference: oit.CheckABReference,
				Inbox:            freehand.Inbox{DB: inbox, Command: freehandhost.Command(platform), CheckPayables: receiver.PayableCheck(oit.CheckPayables)},
				CheckSource: func(ctx context.Context, _ freehand.Scope, _ string, id, conversation string) error {
					return firstsend.CheckAttempt(ctx, mapping, actor, id, conversation, deps)
				}},
		}
		r, err := host.Probe(ctx, oit.Identity{Ledger: string(actor.Ledger), Operator: string(actor.Operator)})
		if r == nil {
			return nil, err
		}
		return entry{r}, nil
	}
	return Bind(deps, c, cfg.PresenceBinary, cfg.PresenceSocket)
}

type entry struct{ target *receiver.Receiver }

func (e entry) Deliver(ctx context.Context, m firstsend.Message, proof string) (employee.ChannelReceipt, error) {
	raw, err := json.Marshal(m)
	if err == nil {
		err = e.target.DeliverPrepared(ctx, raw, proof)
	}
	if err == freehand.ErrUnknown {
		err = employee.ErrDeliveryUnknown
	}
	return employee.ChannelReceipt{}, err
}

func (e entry) Read(ctx context.Context, id, conversation, proof string) (employee.ChannelReceipt, error) {
	reply, err := e.target.Read(ctx, id, conversation, proof)
	if err != nil {
		return employee.ChannelReceipt{}, err
	}
	return employee.ChannelReceipt{MessageID: id, ConversationID: conversation, State: "completed", Reply: reply}, nil
}
