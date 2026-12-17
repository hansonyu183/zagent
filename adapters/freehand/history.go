package freehand

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
)

// HistoryCopy is private to the trusted host. It carries neither a login nor
// permission to reuse the text. Never reconstruct provenance from model output.
type HistoryCopy struct {
	owner   Scope
	text    string
	sources []historySource
}

type historySource struct {
	id, conversation string
	numbers          []string
	payable          bool
}

// HistorySessions returns native IDs for a trusted, quiescent owner snapshot.
// The last turn includes all earlier sources. Content approval is separate.
func (b Inbox) HistorySessions(ctx context.Context, owner Scope) ([]string, error) {
	rows, err := b.DB.Query(ctx, `SELECT DISTINCT ON (native_session) native_session,message_id,conversation
 FROM freehand_messages WHERE ledger=$1 AND operator_id=$2 AND agent=$3
 AND native_session<>'' AND turn>0 AND reply IS NOT NULL
 ORDER BY native_session,turn DESC`, owner.Ledger, owner.Operator, owner.Agent)
	if err != nil {
		return nil, err
	}
	type session struct{ ID, Message, Conversation string }
	candidates, err := pgx.CollectRows(rows, pgx.RowToStructByPos[session])
	if err != nil {
		return nil, err
	}
	guarded := b.ForHistory()
	ids := make([]string, 0, len(candidates))
	for _, row := range candidates {
		c, err := guarded.history(ctx, row.Message, row.Conversation)
		if err == errSource {
			continue
		}
		if err != nil {
			return nil, err
		}
		if c.owner != owner {
			return nil, errSource
		}
		ids = append(ids, row.ID)
	}
	return ids, nil
}

// CopyAB takes the complete dependency list from a completed Inbox turn,
// including earlier turns. Plain history lacks verified AB provenance.
func (b Inbox) CopyAB(ctx context.Context, id, conversation string) (HistoryCopy, error) {
	c, err := b.ForHistory().history(ctx, id, conversation)
	if err != nil {
		return HistoryCopy{}, err
	}
	if len(c.sources[0].numbers) == 0 {
		return HistoryCopy{}, errSource
	}
	return c, nil
}

// SummarizeAB consumes host-held copies in a fresh turn. The host must admit
// the task separately. No caller-supplied text, recipient or session is used.
func (b Inbox) SummarizeAB(ctx context.Context, copies ...HistoryCopy) (HistoryCopy, error) {
	if len(copies) == 0 || b.Command == nil {
		return HistoryCopy{}, ErrUnknown
	}
	guarded := b.ForHistory()
	var texts []string
	result := HistoryCopy{owner: copies[0].owner}
	for _, c := range copies {
		if len(c.sources) == 0 || c.owner != result.owner {
			return HistoryCopy{}, errSource
		}
		for _, origin := range c.sources {
			s, err := guarded.scope(ctx, "read", origin.id, origin.conversation)
			if err != nil || s != c.owner || b.checkSources(ctx, s, origin.numbers, origin.payable) != nil {
				return HistoryCopy{}, errSource
			}
		}
		result.sources = append(result.sources, c.sources...)
		texts = append(texts, c.text)
	}
	data, _ := json.Marshal(texts)
	reply, err := RunTask(ctx, b.Command(ctx, result.owner.Agent), "仅归纳以下历史回复："+string(data))
	if err != nil {
		return HistoryCopy{}, err
	}
	result.text = reply
	return result, nil
}
