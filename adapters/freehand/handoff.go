package freehand

import (
	"context"
	"encoding/json"
	"errors"
)

// HandoffAB starts a fresh progress summary for the same authenticated owner.
// Recent messages must be the original deliveries, not new prompts. The trusted
// caller admits the target and supplies Current and CheckAB for every reuse.
// An excluded source drops its entire derived item, never just a substring.
func (b Inbox) HandoffAB(ctx context.Context, recent []Message, summaries ...HistoryCopy) (HistoryCopy, error) {
	if b.DB == nil || b.CheckAB == nil {
		return HistoryCopy{}, ErrConflict
	}
	var selected []HistoryCopy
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
		// Inbox stores no question text. Match the exact signed payload
		// against its private completion before admitting the original text.
		if m.ReplyTo != "" || m.Context.Filters != nil || !m.Context.valid(turn.owner.Ledger) {
			return HistoryCopy{}, ErrConflict
		}
		digest := m.Fingerprint()
		err = b.DB.QueryRow(ctx, `SELECT 1 FROM freehand_messages
 WHERE ledger=$1 AND operator_id=$2 AND agent=$3 AND message_id=$4 AND conversation=$5
 AND fingerprint=$6 AND turn>0 AND reply=$7`,
			turn.owner.Ledger, turn.owner.Operator, turn.owner.Agent, m.MessageID, m.ConversationID, digest[:], turn.text).Scan(nil)
		if err != nil {
			return HistoryCopy{}, ErrConflict
		}
		pair, _ := json.Marshal(struct {
			User      string     `json:"user"`
			Document  *Document  `json:"document,omitempty"`
			Selection []Selected `json:"selection,omitempty"`
			Assistant string     `json:"assistant"`
		}{m.Text, m.Context.Document, m.Context.Selection, turn.text})
		turn.text = string(pair)
		selected = append(selected, turn)
	}
	if len(selected) == 0 {
		return HistoryCopy{}, errSource
	}
	// Recheck survivors immediately before use and retain their provenance.
	return b.SummarizeAB(ctx, selected...)
}
