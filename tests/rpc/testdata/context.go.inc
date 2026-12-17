// Compiled only in the #89 test archive. The host supplies its own checked
// copies, never source labels or summary text from the target framework.
package freehand

import (
	"context"
	"encoding/json"
	"errors"
)

func (b Inbox) ProbeContext(ctx context.Context, recent []Message, summaries []HistoryCopy, want string) (HistoryCopy, error) {
	var selected []HistoryCopy
	// Never split a derived item. One lost source excludes its entire text.
items:
	for _, c := range summaries {
		for _, ref := range c.sources {
			current, err := b.CopyAB(ctx, ref.id, ref.conversation)
			if errors.Is(err, errSource) {
				continue items
			}
			if err != nil || current.owner != c.owner {
				return HistoryCopy{}, ErrUnknown
			}
		}
		c.text = "summary: " + c.text
		selected = append(selected, c)
	}
	for _, m := range recent {
		turn, err := b.CopyAB(ctx, m.MessageID, m.ConversationID)
		if errors.Is(err, errSource) {
			continue
		}
		if err != nil {
			return HistoryCopy{}, err
		}
		// Bind the signed question to the collected native turn. Do not
		// trust arbitrary user text from the index or import a session ID.
		digest := m.Fingerprint()
		err = b.DB.QueryRow(ctx, `SELECT 1
 FROM turns t JOIN turn_sources x USING(agent,sid,n)
 JOIN freehand_messages m ON (m.ledger,m.operator_id,m.agent,m.message_id,m.conversation,m.native_session,m.turn)
   =(x.ledger,x.operator_id,x.agent,x.message_id,x.conversation,x.sid,x.n)
 WHERE (x.ledger,x.operator_id,x.agent,x.message_id,x.conversation,t.body->>'assistant',m.fingerprint)=($1,$2,$3,$4,$5,$6,$7)`,
			turn.owner.Ledger, turn.owner.Operator, turn.owner.Agent, m.MessageID, m.ConversationID, turn.text, digest[:]).Scan(nil)
		if err != nil {
			return HistoryCopy{}, err
		}
		pair, _ := json.Marshal(map[string]any{"user": m.Text, "document": m.Context.Document, "assistant": turn.text})
		turn.text = string(pair)
		selected = append(selected, turn)
	}
	// #89 rechecks every retained dependency at consumption and propagates
	// the union to the next summary. Use a fresh native session each way.
	next, err := b.SummarizeAB(ctx, selected...)
	if err == nil && next.text != want {
		return HistoryCopy{}, errors.New("unexpected framework receipt")
	}
	return next, err
}
