// Package freehand receives text turns inside a trusted local caller, outside the sandbox.
package freehand

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Schema installs or upgrades private Agent storage before serving messages.
// Turn zero groups pre-upgrade text without inferring order. New claims
// start with NULL until the runtime returns a terminal receipt.
const Schema = `
CREATE TABLE IF NOT EXISTS freehand_messages (
 ledger text NOT NULL, operator_id text NOT NULL, message_id text NOT NULL,
 agent text NOT NULL, conversation text NOT NULL, fingerprint bytea NOT NULL,
 native_session text, reply text,
 PRIMARY KEY (ledger,operator_id,message_id)
);
ALTER TABLE freehand_messages
 ADD COLUMN IF NOT EXISTS ab_number text,
 ADD COLUMN IF NOT EXISTS ab_selection jsonb,
 ADD COLUMN IF NOT EXISTS payable_filters boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS memory_version bigint NOT NULL DEFAULT 0,
 ADD COLUMN IF NOT EXISTS preferences jsonb,
 ADD COLUMN IF NOT EXISTS turn bigint DEFAULT 0;
ALTER TABLE freehand_messages ALTER COLUMN turn DROP DEFAULT;
CREATE UNIQUE INDEX IF NOT EXISTS freehand_revisions ON freehand_messages(ledger,operator_id,agent,memory_version)
 WHERE preferences IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS freehand_pending ON freehand_messages(ledger,operator_id,agent,conversation)
 WHERE reply IS NULL;`

type Scope struct{ Ledger, Operator, Agent string }

// Document is a locator, never a receipt or an authorization.
type Document struct {
	Ledger string `json:"ledger"`
	Type   string `json:"type"`
	Number string `json:"number"`
}

type Selected struct {
	Document
	ID string `json:"id"`
}

const MaxSelection = 50

func (d Document) valid(ledger string) bool {
	return d.Ledger == ledger && d.Type == "AB" && d.Number != "" && !strings.ContainsRune(d.Number, 0)
}

// PayableFilters describes a requested scope, never permission to query or export.
type PayableFilters struct {
	Ledger     string `json:"ledger"`
	Report     string `json:"report"`
	Supplier   string `json:"supplier"`
	DueThrough string `json:"due_through"`
}

type References struct {
	Filters   *PayableFilters
	Document  *Document
	Selection []Selected
}

func (r References) valid(ledger string) bool {
	if f := r.Filters; f != nil {
		_, err := time.Parse(time.DateOnly, f.DueThrough)
		// ds_012 starts at the first of the month three months before due_through.
		return r.Document == nil && r.Selection == nil && f.Ledger == ledger && f.Report == "ds_012" &&
			f.Supplier != "" && utf8.ValidString(f.Supplier) && utf8.RuneCountInString(f.Supplier) <= 16 &&
			f.Supplier == strings.TrimSpace(f.Supplier) && strings.IndexFunc(f.Supplier, unicode.IsControl) < 0 &&
			err == nil && f.DueThrough >= "0001-04-01"
	}
	if r.Document != nil {
		return r.Selection == nil && r.Document.valid(ledger)
	}
	if r.Selection == nil {
		return true
	}
	if len(r.Selection) == 0 || len(r.Selection) > MaxSelection {
		return false
	}
	seen := make(map[string]bool, len(r.Selection))
	for _, row := range r.Selection {
		id, err := strconv.ParseInt(row.ID, 10, 32)
		if !row.valid(ledger) || err != nil || id <= 0 || strconv.FormatInt(id, 10) != row.ID || seen[row.ID] {
			return false
		}
		seen[row.ID] = true
	}
	return true
}

// No channel identity or native session is accepted.
type Message struct {
	MessageID, ConversationID, Entry, Text string
	Context                                References
	ReplyTo                                string
}

// Fingerprint binds the original first-send entry and exact text bytes, including the optional OIT reference domain.
func (m Message) Fingerprint() [sha256.Size]byte {
	if f := m.Context.Filters; f != nil {
		fields := []string{"oit.filters.v1", m.Entry, f.Ledger, f.Report, f.Supplier, f.DueThrough, m.Text}
		return sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	}
	if rows := m.Context.Selection; rows != nil {
		fields := []string{"oit.ab.selection.v1", m.Entry, strconv.Itoa(len(rows))}
		for _, r := range rows {
			fields = append(fields, r.Ledger, r.Type, r.ID, r.Number)
		}
		return sha256.Sum256([]byte(strings.Join(append(fields, m.Text), "\x00")))
	}
	if d := m.Context.Document; d != nil {
		return sha256.Sum256([]byte(strings.Join([]string{"oit.ab.v1", m.Entry, d.Ledger, d.Type, d.Number, m.Text}, "\x00")))
	}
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
	// PersonalMemory enables explicit preferences only for verified personal Freehand chats.
	PersonalMemory bool
	// Current must verify the present caller, purpose, active target and source
	// permissions (including prior context or the requested result) on every call.
	Current func(ctx context.Context, purpose, messageID, conversationID string) (Scope, error)
	// CheckAB must reauthorize each original reference with the current caller.
	CheckAB func(context.Context, Scope, string) error
	// CheckPayables rechecks non-export access to ds_012 for this caller.
	// Missing access denies use of the original turn and all derived replies.
	CheckPayables func(context.Context, Scope) error
	// Command resolves the verified Agent to its private Freehand runtime stdin/stdout.
	Command func(ctx context.Context, agent string) *exec.Cmd
	// Observe runs synchronously only on the executing delivery.
	Observe func(scope Scope, messageID, conversationID string, progress Progress)
}

var errSource = errors.New("message source unavailable")
var ErrConflict = errors.New("conflicting delivery")

// ErrCancelled confirms only native interruption, never a business rollback.
// Keep the conversation fenced by freehand_pending until reconciled.
var ErrCancelled = errors.New("Freehand turn cancelled")
var ErrUnknown = errors.New("reconcile by original message ID")

func (b Inbox) scope(ctx context.Context, purpose, id, conversation string) (Scope, error) {
	if b.Current != nil && strings.TrimSpace(id) != "" && strings.TrimSpace(conversation) != "" {
		s, err := b.Current(ctx, purpose, id, conversation)
		if err == errSource {
			return Scope{}, errSource
		}
		if err == nil && s.Ledger != "" && s.Operator != "" && s.Agent != "" {
			return s, nil
		}
	}
	return Scope{}, errors.New("unverified scope")
}

// Only a verified terminal event stores native_session. Cancellation has
// no reply. A claim without either receipt remains unknown after a crash.
func outcome(terminal, done bool) error {
	if done {
		return nil
	}
	if terminal {
		return ErrCancelled
	}
	return ErrUnknown
}

// Fingerprint domains are disjoint only for supported entry names.
func (m Message) supported() bool {
	return (m.Entry == "chat" || m.Entry == "business") && strings.TrimSpace(m.Text) != "" && m.ReplyTo == ""
}

// Cancel the delivery context to interrupt a running turn. Reconcile with
// Read under a fresh authenticated context, never by retrying execution.
func (b Inbox) Deliver(ctx context.Context, m Message) error {
	if b.Command == nil || !m.supported() {
		return errors.New("unsupported delivery")
	}
	s, err := b.scope(ctx, "deliver", m.MessageID, m.ConversationID)
	if err != nil {
		return err
	}
	if !m.Context.valid(s.Ledger) {
		return ErrConflict
	}
	var number *string
	var selection []byte
	text := m.Text
	if f := m.Context.Filters; f != nil {
		filters, _ := json.Marshal(f)
		text += "\ncontext.filters: " + string(filters)
	} else if d := m.Context.Document; d != nil {
		number = &d.Number
		locator, _ := json.Marshal(d)
		text += "\ncontext.document: " + string(locator)
	} else if m.Context.Selection != nil {
		selection, _ = json.Marshal(m.Context.Selection)
		text += "\ncontext.selection: " + string(selection)
	}
	digest := m.Fingerprint()
	key := []any{s.Ledger, s.Operator, m.MessageID, s.Agent, m.ConversationID}
	var fresh, terminal, done, local bool
	var sid string
	var turn, pinned int64
	// The pending index fences the conversation while we check the original
	// sources. A denial rolls back a new claim. Commit before starting Freehand.
	err = pgx.BeginFunc(ctx, b.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO freehand_messages
 (ledger,operator_id,message_id,agent,conversation,fingerprint,ab_number,ab_selection,payable_filters)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING`, append(key, digest[:], number, selection, m.Context.Filters != nil)...)
		if err != nil {
			return err
		}
		fresh = tag.RowsAffected() == 1
		var refs []string
		var payable bool
		if fresh {
			// The pending index excludes another turn. Retained claims give the
			// next position, and all native turns share one session.
			err = tx.QueryRow(ctx, `SELECT COALESCE(max(turn),0)+1,COALESCE(max(native_session),''),
 COALESCE(max(memory_version) FILTER (WHERE native_session IS NOT NULL),0),`+sourceColumns+` `+sourceRows+`
 WHERE ledger=$1 AND operator_id=$2 AND agent=$3 AND conversation=$4`,
				s.Ledger, s.Operator, s.Agent, m.ConversationID).Scan(&turn, &sid, &pinned, &refs, &payable)
		} else {
			var matches bool
			err = tx.QueryRow(ctx, `SELECT agent=$4 AND conversation=$5 AND fingerprint=$6,
 native_session IS NOT NULL, reply IS NOT NULL, history.numbers,history.payable
 FROM freehand_messages m `+sources+` WHERE ledger=$1 AND operator_id=$2 AND message_id=$3`, append(key, digest[:])...).Scan(&matches, &terminal, &done, &refs, &payable)
			if err == nil && !matches {
				return ErrConflict
			}
		}
		if err != nil {
			return err
		}
		if err = b.checkSources(ctx, s, refs, payable); err != nil || !fresh {
			return err
		}
		if b.PersonalMemory {
			local, err = memory(ctx, tx, s, m, sid != "", pinned, turn-1, &text)
		} else if pinned != 0 {
			return ErrMemoryChanged
		}
		return err
	})
	if err != nil {
		if err == ErrMemoryChanged || err == ErrConflict || err == errSource {
			return err
		}
		return ErrUnknown
	}
	if local {
		return nil
	}
	if !fresh {
		return outcome(terminal, done)
	}
	notify := func(p Progress) {
		if b.Observe != nil {
			b.Observe(s, m.MessageID, m.ConversationID, p)
		}
	}
	result, err := run(ctx, b.Command(ctx, s.Agent), text, sid, notify)
	if err != nil {
		return ErrUnknown
	}
	// Finish only the receipt write even if cancellation raced completion.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	tag, err := b.DB.Exec(save, `UPDATE freehand_messages SET turn=$8,native_session=$6,reply=$7
 WHERE ledger=$1 AND operator_id=$2 AND message_id=$3 AND agent=$4 AND conversation=$5 AND native_session IS NULL`,
		append(key, result.Session, result.Reply, turn)...)
	if err != nil || tag.RowsAffected() != 1 {
		return ErrUnknown
	}
	notify(Progress{Type: result.Type, Usage: result.Usage})
	return outcome(true, result.Reply != nil)
}

// A resumed session can use any earlier document. Assign order at completion,
// while the pending index still excludes another execution in this conversation.
const sourceRows = `FROM freehand_messages p
 LEFT JOIN LATERAL jsonb_array_elements(p.ab_selection) WITH ORDINALITY AS sel(item,pos) ON true`

// Keep the signed order within each turn. The pending claim sorts last.
const sourceColumns = `COALESCE(array_agg(COALESCE(p.ab_number,sel.item->>'number') ORDER BY p.turn,sel.pos)
 FILTER (WHERE p.ab_number IS NOT NULL OR p.ab_selection IS NOT NULL),'{}'),bool_or(p.payable_filters)`

const sources = `CROSS JOIN LATERAL (SELECT ` + sourceColumns + ` ` + sourceRows + `
 WHERE p.ledger=m.ledger AND p.operator_id=m.operator_id AND p.agent=m.agent
 AND p.conversation=m.conversation AND (m.turn IS NULL OR p.turn<=m.turn)) history(numbers,payable)`

func (b Inbox) checkSources(ctx context.Context, s Scope, refs []string, payable bool) error {
	if payable && (b.CheckPayables == nil || b.CheckPayables(ctx, s) != nil) {
		return errSource
	}
	for _, number := range refs {
		if b.CheckAB == nil || b.CheckAB(ctx, s, number) != nil {
			return errSource
		}
	}
	return nil
}

// Read never invokes the runtime. Absence does not establish non-acceptance.
func (b Inbox) Read(ctx context.Context, id, conversation string) (string, error) {
	copy, err := b.history(ctx, id, conversation)
	return copy.text, err
}

func (b Inbox) history(ctx context.Context, id, conversation string) (HistoryCopy, error) {
	s, err := b.scope(ctx, "read", id, conversation)
	if err != nil {
		return HistoryCopy{}, err
	}
	var reply *string
	var refs []string
	var payable bool
	err = b.DB.QueryRow(ctx, `SELECT reply,history.numbers,history.payable FROM freehand_messages m `+sources+`
 WHERE ledger=$1 AND operator_id=$2 AND message_id=$3 AND agent=$4 AND conversation=$5 AND (native_session IS NOT NULL OR reply IS NOT NULL)`,
		s.Ledger, s.Operator, id, s.Agent, conversation).Scan(&reply, &refs, &payable)
	if err != nil {
		return HistoryCopy{}, ErrUnknown
	}
	if err = b.checkSources(ctx, s, refs, payable); err != nil {
		return HistoryCopy{}, err
	}
	if reply == nil {
		return HistoryCopy{}, ErrCancelled
	}
	return HistoryCopy{owner: s, text: *reply, sources: []historySource{{id, conversation, refs, payable}}}, nil
}

type event struct {
	Progress
	Session string
	Resumed bool
	Reply   *string
}

// RunTask runs one fresh turn for a trusted scheduler host. The caller owns
// admission, checkpoints and disclosure. Only a native receipt confirms cancellation.
func RunTask(ctx context.Context, cmd *exec.Cmd, text string) (string, error) {
	result, err := run(ctx, cmd, text, "", func(Progress) {})
	if err != nil {
		return "", ErrUnknown
	}
	if result.Type == "cancelled" {
		return "", ErrCancelled
	}
	return *result.Reply, nil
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
