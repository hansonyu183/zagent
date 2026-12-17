// Package freehand receives text turns inside a trusted local caller, outside the sandbox.
package freehand

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"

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

// Fingerprint binds the original first-send entry and exact text bytes.
func (m Message) Fingerprint() [sha256.Size]byte {
	return sha256.Sum256([]byte(m.Entry + "\x00" + m.Text))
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

// ErrCancelled confirms only native interruption, never a business rollback.
// Keep the conversation fenced by freehand_pending until reconciled.
var ErrCancelled = errors.New("Freehand turn cancelled")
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

// Only a verified terminal event stores native_session. Cancellation has
// no reply. A claim without either receipt remains unknown after a crash.
func outcome(terminal, done bool) error {
	if !terminal {
		return ErrUnknown
	}
	if !done {
		return ErrCancelled
	}
	return nil
}

// Cancel the delivery context to interrupt a running turn. Reconcile with
// Read under a fresh authenticated context, never by retrying execution.
func (b Inbox) Deliver(ctx context.Context, m Message) error {
	if b.Command == nil || (m.Entry != "chat" && m.Entry != "business") || strings.TrimSpace(m.Text) == "" || len(m.Context) != 0 || m.ReplyTo != "" {
		return errors.New("unsupported delivery")
	}
	s, err := b.scope(ctx, "deliver", m.MessageID, m.ConversationID)
	if err != nil {
		return err
	}
	digest := m.Fingerprint()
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
		var matches, terminal, done bool
		err = b.DB.QueryRow(ctx, `SELECT agent=$4 AND conversation=$5 AND fingerprint=$6, native_session IS NOT NULL, reply IS NOT NULL
 FROM freehand_messages WHERE ledger=$1 AND operator_id=$2 AND message_id=$3`, append(key, digest[:])...).Scan(&matches, &terminal, &done)
		if err != nil {
			return ErrUnknown
		}
		if !matches {
			return ErrConflict
		}
		return outcome(terminal, done)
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
	result, err := run(ctx, b.Command(ctx, s.Agent), m.Text, sid, notify)
	if err != nil {
		return ErrUnknown
	}
	// Finish only the receipt write even if cancellation raced completion.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	tag, err = b.DB.Exec(save, `UPDATE freehand_messages SET native_session=$6,reply=$7
 WHERE ledger=$1 AND operator_id=$2 AND message_id=$3 AND agent=$4 AND conversation=$5 AND native_session IS NULL`,
		append(key, result.Session, result.Reply)...)
	if err != nil || tag.RowsAffected() != 1 {
		return ErrUnknown
	}
	notify(Progress{Type: result.Type, Usage: result.Usage})
	return outcome(true, result.Reply != nil)
}

// Read never invokes the runtime. Absence does not establish non-acceptance.
func (b Inbox) Read(ctx context.Context, id, conversation string) (string, error) {
	s, err := b.scope(ctx, "read", id, conversation)
	if err != nil {
		return "", err
	}
	var reply *string
	err = b.DB.QueryRow(ctx, `SELECT reply FROM freehand_messages
 WHERE ledger=$1 AND operator_id=$2 AND message_id=$3 AND agent=$4 AND conversation=$5 AND native_session IS NOT NULL`,
		s.Ledger, s.Operator, id, s.Agent, conversation).Scan(&reply)
	if err != nil {
		return "", ErrUnknown
	}
	if reply == nil {
		return "", ErrCancelled
	}
	return *reply, nil
}

type event struct {
	Progress
	Session string
	Resumed bool
	Reply   *string
}

func run(ctx context.Context, cmd *exec.Cmd, text, sid string, notify func(Progress)) (event, error) {
	request := map[string]string{"message": text}
	if sid != "" {
		request["session"] = sid
	}
	if cmd == nil {
		return event{}, ErrUnknown
	}
	// Keep the private stdin open. Killing docker exec would lose the
	// receipt without necessarily interrupting the sandbox process.
	cmd.Cancel = nil
	cmd.WaitDelay = 8 * time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return event{}, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return event{}, err
	}
	if err = cmd.Start(); err != nil {
		return event{}, err
	}
	var result event
	if err = json.NewEncoder(in).Encode(request); err == nil {
		result, err = consume(ctx, in, out, sid, notify)
	}
	in.Close()
	out.Close()
	waitErr := cmd.Wait()
	if err != nil {
		return event{}, err
	}
	if result.Type == "cancelled" {
		if cmd.ProcessState.ExitCode() != 130 {
			return event{}, ErrUnknown
		}
		return result, nil
	}
	return result, waitErr
}

func consume(ctx context.Context, in io.Writer, out io.Reader, sid string, notify func(Progress)) (event, error) {
	stream := json.NewDecoder(out)
	var start event
	if stream.Decode(&start) != nil || start.Type != "session" || start.Session == "" ||
		start.Resumed != (sid != "") || sid != "" && start.Session != sid {
		return event{}, ErrUnknown
	}
	stop := context.AfterFunc(ctx, func() { in.Write([]byte{3}) })
	defer stop()
	for {
		var next event
		if stream.Decode(&next) != nil {
			return event{}, ErrUnknown
		}
		switch next.Type {
		case "model_call", "tool_start", "tool_end", "text":
			notify(Progress{Type: next.Type, Delta: next.Delta})
		case "completed", "cancelled":
			if next.Session != start.Session || stream.Decode(&event{}) != io.EOF {
				return event{}, ErrUnknown
			}
			if next.Type == "cancelled" {
				return event{Progress: Progress{Type: "cancelled"}, Session: start.Session}, nil
			}
			if next.Reply == nil || next.Usage == nil {
				return event{}, ErrUnknown
			}
			return next, nil
		default:
			return event{}, ErrUnknown
		}
	}
}
