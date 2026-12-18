package freehand

import (
	"context"
	"encoding/json"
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

// CopyAB takes the complete dependency list from a completed Inbox turn,
// including earlier turns. Plain history lacks verified AB provenance.
func (b Inbox) CopyAB(ctx context.Context, id, conversation string) (HistoryCopy, error) {
	c, err := b.history(ctx, id, conversation)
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
	var texts []string
	result := HistoryCopy{owner: copies[0].owner}
	for _, c := range copies {
		if len(c.sources) == 0 || c.owner != result.owner {
			return HistoryCopy{}, errSource
		}
		for _, origin := range c.sources {
			s, err := b.scope(ctx, "read", origin.id, origin.conversation)
			if err != nil || s != c.owner || b.checkSources(ctx, s, origin.numbers, origin.payable) != nil {
				return HistoryCopy{}, errSource
			}
		}
		result.sources = append(result.sources, c.sources...)
		texts = append(texts, c.text)
	}
	data, _ := json.Marshal(texts)
	turn, err := run(ctx, b.Command(ctx, result.owner.Agent), "仅归纳以下历史回复："+string(data), "", func(Progress) {})
	if err != nil {
		return HistoryCopy{}, err
	}
	if turn.Type == "cancelled" {
		return HistoryCopy{}, ErrCancelled
	}
	result.text = *turn.Reply
	return result, nil
}
