// Package freehand receives text turns inside a trusted local caller, outside the sandbox.
package freehand

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Install once in private Agent storage, never on the message path.
const Schema = `
CREATE TABLE freehand_messages (
 ledger text NOT NULL, operator_id text NOT NULL, message_id text NOT NULL,
 agent text NOT NULL, conversation text NOT NULL, fingerprint bytea NOT NULL,
 native_session text, reply text,
 PRIMARY KEY (ledger,operator_id,message_id)
);
CREATE UNIQUE INDEX freehand_pending ON freehand_messages(ledger,operator_id,agent,conversation)
 WHERE reply IS NULL;`

type Scope struct{ Ledger, Operator, Agent string }

// Message is the text-only subset. No channel identity or native session is accepted.
type Message struct {
	MessageID, ConversationID, Entry, Text string
	Context                                map[string]any
	ReplyTo                                string
}

// Progress is private to the trusted host. Usage is the cumulative native
// session receipt, not a per-turn charge.
type Progress struct {
	Type, Delta string
	Usage       map[string]json.RawMessage
}

type Inbox struct {
	DB *pgxpool.Pool
	// Current must verify the present caller, purpose, active target and source
	// permissions (including prior context or the requested result) on every call.
	Current func(ctx context.Context, purpose, messageID, conversationID string) (Scope, error)
	// Command resolves the verified Agent to its private Freehand runtime stdin/stdout.
	Command func(ctx context.Context, agent string) *exec.Cmd
	// Observe runs synchronously only on the executing delivery.
	Observe func(scope Scope, messageID, conversationID string, progress Progress)
}

var ErrConflict = errors.New("conflicting delivery")
var ErrUnknown = errors.New("reconcile by original message ID")

func (b Inbox) scope(ctx context.Context, purpose, id, conversation string) (Scope, error) {
	if b.Current != nil && strings.TrimSpace(id) != "" && strings.TrimSpace(conversation) != "" {
		s, err := b.Current(ctx, purpose, id, conversation)
		if err == nil && s.Ledger != "" && s.Operator != "" && s.Agent != "" {
			return s, nil
		}
	}
	return Scope{}, errors.New("unverified scope")
}

// Deliver returns only execution status. A committed claim without a final
// reply stays unknown even across a crash. Never re-execute it on timeout.
func (b Inbox) Deliver(ctx context.Context, m Message) error {
	if b.Command == nil || (m.Entry != "chat" && m.Entry != "business") || strings.TrimSpace(m.Text) == "" || len(m.Context) != 0 || m.ReplyTo != "" {
		return errors.New("unsupported delivery")
	}
	s, err := b.scope(ctx, "deliver", m.MessageID, m.ConversationID)
	if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(m.Entry + "\x00" + m.Text))
	key := []any{s.Ledger, s.Operator, m.MessageID, s.Agent, m.ConversationID}
	// Autocommit before starting the child. The partial unique index also
	// prevents a second first turn while a conversation is unresolved.
	tag, err := b.DB.Exec(ctx, `INSERT INTO freehand_messages
 (ledger,operator_id,message_id,agent,conversation,fingerprint)
 VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, append(key, digest[:])...)
	if err != nil {
		return ErrUnknown
	}
	if tag.RowsAffected() == 0 {
		var matches, done bool
		err = b.DB.QueryRow(ctx, `SELECT agent=$4 AND conversation=$5 AND fingerprint=$6, reply IS NOT NULL
 FROM freehand_messages WHERE ledger=$1 AND operator_id=$2 AND message_id=$3`, append(key, digest[:])...).Scan(&matches, &done)
		if err != nil {
			return ErrUnknown
		}
		if !matches {
			return ErrConflict
		}
		if !done {
			return ErrUnknown
		}
		return nil
	}
	var sid string
	err = b.DB.QueryRow(ctx, `SELECT native_session FROM freehand_messages
 WHERE ledger=$1 AND operator_id=$2 AND agent=$3 AND conversation=$4 AND reply IS NOT NULL LIMIT 1`,
		s.Ledger, s.Operator, s.Agent, m.ConversationID).Scan(&sid)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return ErrUnknown
	}
	notify := func(p Progress) {
		if b.Observe != nil {
			b.Observe(s, m.MessageID, m.ConversationID, p)
		}
	}
	result, err := run(b.Command(ctx, s.Agent), m.Text, sid, notify)
	if err != nil {
		return ErrUnknown
	}
	tag, err = b.DB.Exec(ctx, `UPDATE freehand_messages SET native_session=$6,reply=$7
 WHERE ledger=$1 AND operator_id=$2 AND message_id=$3 AND agent=$4 AND conversation=$5 AND reply IS NULL`,
		append(key, result.Session, *result.Reply)...)
	if err != nil || tag.RowsAffected() != 1 {
		return ErrUnknown
	}
	notify(Progress{Type: result.Type, Usage: result.Usage})
	return nil
}

// Read never invokes the runtime. Absence does not establish non-acceptance.
func (b Inbox) Read(ctx context.Context, id, conversation string) (string, error) {
	s, err := b.scope(ctx, "read", id, conversation)
	if err != nil {
		return "", err
	}
	var reply string
	err = b.DB.QueryRow(ctx, `SELECT reply FROM freehand_messages
 WHERE ledger=$1 AND operator_id=$2 AND message_id=$3 AND agent=$4 AND conversation=$5 AND reply IS NOT NULL`,
		s.Ledger, s.Operator, id, s.Agent, conversation).Scan(&reply)
	if err != nil {
		return "", ErrUnknown
	}
	return reply, nil
}

type event struct {
	Progress
	Session string
	Resumed bool
	Reply   *string
}

func run(cmd *exec.Cmd, text, sid string, notify func(Progress)) (event, error) {
	request := map[string]string{"message": text}
	if sid != "" {
		request["session"] = sid
	}
	if cmd == nil {
		return event{}, ErrUnknown
	}
	var input bytes.Buffer
	if err := json.NewEncoder(&input).Encode(request); err != nil {
		return event{}, err
	}
	cmd.Stdin = &input
	out, err := cmd.StdoutPipe()
	if err != nil {
		return event{}, err
	}
	if err = cmd.Start(); err != nil {
		return event{}, err
	}
	result, err := consume(out, sid, notify)
	out.Close()
	if waitErr := cmd.Wait(); waitErr != nil {
		return event{}, waitErr
	}
	return result, err
}

func consume(out io.Reader, sid string, notify func(Progress)) (event, error) {
	stream := json.NewDecoder(out)
	var start event
	if stream.Decode(&start) != nil || start.Type != "session" || start.Session == "" ||
		start.Resumed != (sid != "") || sid != "" && start.Session != sid {
		return event{}, ErrUnknown
	}
	for {
		var next event
		if stream.Decode(&next) != nil {
			return event{}, ErrUnknown
		}
		switch next.Type {
		case "model_call", "tool_start", "tool_end", "text":
			notify(Progress{Type: next.Type, Delta: next.Delta})
		case "completed":
			if next.Session != start.Session || next.Reply == nil || next.Usage == nil || stream.Decode(&event{}) != io.EOF {
				return event{}, ErrUnknown
			}
			return next, nil
		default:
			return event{}, ErrUnknown
		}
	}
}
