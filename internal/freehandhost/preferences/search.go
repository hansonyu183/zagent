package preferences

import (
	"context"
	"errors"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/internal/endpoint"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5"
)

// The deployment's read policy must independently authorize the original
// source and both complete bodies. Never derive approval from the index.
func (h Host) permit(ctx context.Context, s freehand.Scope, hit freehand.HistoryHit) ([32]byte, [32]byte, error) {
	type permit struct{ Question, Reply []byte }
	rows, err := h.Private.Query(ctx, `SELECT question_sha256, reply_sha256 FROM public.zagent_history_permits
 WHERE ledger=$1 AND operator_id=$2 AND agent=$3 AND message_id=$4 AND conversation=$5 AND turn=$6`,
		s.Ledger, s.Operator, s.Agent, hit.MessageID, hit.Conversation, hit.Turn)
	if err != nil {
		return [32]byte{}, [32]byte{}, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[permit])
	if err != nil {
		return [32]byte{}, [32]byte{}, err
	}
	if len(p.Question) != 32 || len(p.Reply) != 32 {
		return [32]byte{}, [32]byte{}, unavailable
	}
	return [32]byte(p.Question), [32]byte(p.Reply), nil
}

func (h Host) search(ctx context.Context, q request) ([]endpoint.HistoryHit, error) {
	id, err := h.partition(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Admin {
		var other bool
		err = h.Private.QueryRow(ctx, `SELECT EXISTS(SELECT FROM freehand_messages
 WHERE agent=$1 AND (ledger,operator_id)<>($2,$3))`, q.Target, id.Ledger, id.Operator).Scan(&other)
		if err != nil {
			return nil, err
		}
		if other {
			return nil, governance.Conflict
		}
	}
	owner := freehand.Scope{Ledger: id.Ledger, Operator: id.Operator, Agent: q.Target}
	// The adapter normalizes scope errors and hides denied candidates.
	// Preserve binding failures and policy outages for the management API.
	var failed error
	index := freehand.HistoryIndex{
		Inbox: freehand.Inbox{DB: h.Private,
			Current: func(ctx context.Context, _, _, _ string) (freehand.Scope, error) {
				current, err := h.partition(ctx, q)
				if err == nil && current != id {
					err = governance.Forbidden
				}
				if err != nil {
					failed = err
				}
				return owner, err
			},
			CheckAB: func(ctx context.Context, s freehand.Scope, number string) error {
				return oit.CheckABReference(ctx, oit.Binding{Agent: s.Agent, Identity: id}, s.Ledger, number)
			},
			CheckPayables: firstsend.PayableCheck(oit.CheckPayables),
		},
		Permit: func(ctx context.Context, s freehand.Scope, hit freehand.HistoryHit) ([32]byte, [32]byte, error) {
			question, reply, err := h.permit(ctx, s, hit)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				failed = err
			}
			return question, reply, err
		},
	}
	hits, err := index.Search(ctx, owner, *q.Term)
	if failed != nil {
		return nil, failed
	}
	if err != nil {
		return nil, err
	}
	out := make([]endpoint.HistoryHit, len(hits))
	for i, hit := range hits {
		out[i] = endpoint.HistoryHit(hit)
	}
	return out, nil
}
