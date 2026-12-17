package freehand

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Only closed choices from a verified personal chat can become preferences.
// Never persist an arbitrary prompt, tool output, or a model-supplied source.
var choices = map[string][]string{
	"格式": {"表格", "列表", "段落"},
	"详略": {"简洁", "详细"},
	"语言": {"中文", "英文", "中英双语"},
	"顺序": {"结论优先", "过程优先"},
}

type preferences map[string]string

func (p preferences) search(query string) string {
	var hits []string
	for k, v := range p {
		line := k + "=" + v
		if strings.Contains(line, query) {
			hits = append(hits, line)
		}
	}
	sort.Strings(hits)
	return strings.Join(hits, "，")
}

func (p preferences) edit(args []string) (string, bool, error) {
	switch len(args) {
	case 0, 1:
		hits := p.search(strings.Join(args, ""))
		if hits == "" {
			hits = "无匹配记忆"
		}
		return hits, false, nil
	case 2:
		if args[0] == "忘记" && p[args[1]] != "" {
			delete(p, args[1])
			return "已忘记" + args[1], true, nil
		}
	case 3:
		op, k, v := args[0], args[1], args[2]
		if (op == "记住" && p[k] == "") || (op == "修改" && p[k] != "") {
			for _, allowed := range choices[k] {
				if v == allowed {
					p[k] = v
					return "已" + op + k + "=" + v, true, nil
				}
			}
		}
	}
	return "", false, ErrConflict
}

// Run inside the fresh claim. Only mutations store snapshots. Native turns
// pin their revision so resuming cannot silently restore forgotten context.
func memory(ctx context.Context, tx pgx.Tx, s Scope, m Message, resume bool, pinned, priorTurn int64, text *string) (bool, error) {
	fields := strings.Fields(m.Text)
	command := fields[0] == "/记忆"
	if command && (m.Entry != "chat" || m.Context.Document != nil || m.Context.Filters != nil || m.Context.Selection != nil) {
		return false, ErrConflict
	}
	key := []any{s.Ledger, s.Operator, s.Agent}
	var version int64
	var p preferences
	err := tx.QueryRow(ctx, `SELECT memory_version,preferences FROM freehand_messages
 WHERE ledger=$1 AND operator_id=$2 AND agent=$3 AND preferences IS NOT NULL
 ORDER BY memory_version DESC LIMIT 1`, key...).Scan(&version, &p)
	if errors.Is(err, pgx.ErrNoRows) {
		p = preferences{}
	} else if err != nil {
		return false, err
	}
	if command {
		reply, changed, err := p.edit(fields[1:])
		if err != nil {
			return false, err
		}
		if changed {
			version++
		} else {
			p = nil
		}
		// Keep the prior source boundary without consuming a native turn.
		_, err = tx.Exec(ctx, `UPDATE freehand_messages SET turn=$7,reply=$4,memory_version=$5,preferences=$6
 WHERE ledger=$1 AND operator_id=$2 AND message_id=$3`, s.Ledger, s.Operator, m.MessageID, reply, version, p, priorTurn)
		return true, err
	}
	if resume {
		if pinned != version {
			return false, ErrMemoryChanged
		}
		return false, nil
	}
	if len(p) > 0 {
		*text = "本人回复偏好：" + p.search("") + "\n" + *text
	}
	if version != 0 {
		_, err = tx.Exec(ctx, `UPDATE freehand_messages SET memory_version=$4
 WHERE ledger=$1 AND operator_id=$2 AND message_id=$3`, s.Ledger, s.Operator, m.MessageID, version)
		return false, err
	}
	return false, nil
}

var ErrMemoryChanged = errors.New("preferences changed, start a new conversation")

// ForHistory restricts a copy of the trusted Inbox to history consumption.
// Use it for both acquisition and reuse, including already held summaries.
// A signed receipt read on the original Inbox remains available after edits.
func (b Inbox) ForHistory() Inbox {
	current, db := b.Current, b.DB
	b.Current = func(ctx context.Context, purpose, id, conversation string) (Scope, error) {
		if current == nil || db == nil || purpose != "read" {
			return Scope{}, errSource
		}
		s, err := current(ctx, purpose, id, conversation)
		if err != nil {
			return Scope{}, err
		}
		// Only the first native turn pins the version. A later turn can quote
		// that same preference. Local command receipts have no native session.
		err = db.QueryRow(ctx, `SELECT 1 FROM freehand_messages m
 JOIN freehand_messages first_turn USING(ledger,operator_id,agent,conversation,native_session)
 WHERE (m.ledger,m.operator_id,m.agent,m.message_id,m.conversation)=($1,$2,$3,$4,$5)
 AND m.native_session<>'' AND m.reply IS NOT NULL AND first_turn.turn=1
 AND (first_turn.memory_version=0 OR first_turn.memory_version=(
   SELECT max(memory_version) FROM freehand_messages
   WHERE ledger=$1 AND operator_id=$2 AND agent=$3 AND preferences IS NOT NULL
 ))`, s.Ledger, s.Operator, s.Agent, id, conversation).Scan(nil)
		if errors.Is(err, pgx.ErrNoRows) {
			return Scope{}, errSource
		}
		return s, err
	}
	return b
}
