package freehand

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
)

// HistorySchema is installed separately, only in the private Inbox database.
// The original reply stays in freehand_messages. Each append pins its origin.
const HistorySchema = `
CREATE TABLE IF NOT EXISTS freehand_history (
 ledger text, operator_id text, agent text, native_session text, turn bigint,
 message_id text NOT NULL, question text NOT NULL, words tsvector NOT NULL,
 input_tokens bigint NOT NULL, output_tokens bigint NOT NULL, digest text,
 PRIMARY KEY (ledger,operator_id,agent,native_session,turn),
 UNIQUE (ledger,operator_id,message_id),
 FOREIGN KEY (ledger,operator_id,message_id) REFERENCES freehand_messages
);
CREATE INDEX IF NOT EXISTS freehand_history_words ON freehand_history USING gin(words);`

type HistoryHit struct {
	MessageID, Conversation string
	Turn                    int64
}

// HistoryPermit supplies the two approved SHA-256 digests of the complete
// native question and reply. The trusted owner policy runs outside the sandbox.
type HistoryPermit func(context.Context, Scope, HistoryHit) (question, reply [32]byte, err error)

type HistoryIndex struct {
	Inbox  Inbox
	Permit HistoryPermit
}

type indexedTurn struct {
	HistoryHit
	Question string
}

func (x HistoryIndex) approved(ctx context.Context, s Scope, h HistoryHit) ([2]string, error) {
	if x.Permit == nil {
		return [2]string{}, errSource
	}
	c, err := x.Inbox.ForHistory().history(ctx, h.MessageID, h.Conversation)
	if err != nil {
		return [2]string{}, err
	}
	if c.owner != s {
		return [2]string{}, errSource
	}
	q, a, err := x.Permit(ctx, s, h)
	if err != nil || sha256.Sum256([]byte(c.text)) != a {
		return [2]string{}, errSource
	}
	return [2]string{hex.EncodeToString(q[:]), hex.EncodeToString(a[:])}, nil
}

func hashText(text string) string {
	digest := sha256.Sum256([]byte(text))
	return hex.EncodeToString(digest[:])
}

// Search exposes only currently authorized locators. Use the original Inbox
// for an authenticated read or CopyAB for subsequent reuse.
func (x HistoryIndex) Search(ctx context.Context, s Scope, term string) ([]HistoryHit, error) {
	rows, err := x.Inbox.DB.Query(ctx, `SELECT h.message_id,m.conversation,h.turn,h.question
 FROM freehand_history h JOIN freehand_messages m
 USING(ledger,operator_id,agent,native_session,turn,message_id)
 WHERE h.ledger=$1 AND h.operator_id=$2 AND h.agent=$3
 AND h.words @@ plainto_tsquery('simple',$4) ORDER BY h.native_session,h.turn`, s.Ledger, s.Operator, s.Agent, term)
	if err != nil {
		return nil, err
	}
	candidates, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (indexedTurn, error) {
		var t indexedTurn
		err := row.Scan(&t.MessageID, &t.Conversation, &t.Turn, &t.Question)
		return t, err
	})
	if err != nil {
		return nil, err
	}
	var hits []HistoryHit
	for _, c := range candidates {
		approved, err := x.approved(ctx, s, c.HistoryHit)
		if err == errSource {
			continue
		}
		if err != nil {
			return nil, err
		}
		if hashText(c.Question) == approved[0] {
			hits = append(hits, c.HistoryHit)
		}
	}
	return hits, nil
}

type delta struct {
	Rows []struct {
		Turn            int64
		User, Assistant string
		Input           int64 `json:"input_tokens"`
		Output          int64 `json:"output_tokens"`
	}
	Digest string
}

// RunBatch consumes only a trusted host's existing claim for the history plan.
// It never claims adjacent work or decides the outcome of a recovery attempt.
func (x HistoryIndex) RunBatch(ctx context.Context, queue scheduler.Queue, s Scope, id int64, attempt int) error {
	if queue.DB == nil || x.Inbox.DB == nil || queue.DB == x.Inbox.DB || x.Inbox.Command == nil || x.Inbox.Current == nil || x.Permit == nil || s.Ledger == "" || s.Operator == "" {
		return errSource
	}
	report := func(action string) scheduler.Reply {
		raw, _ := json.Marshal(scheduler.Request{Action: action, ID: id, Attempt: attempt})
		return queue.Handle(ctx, s.Agent, false, raw)
	}
	b, ok := report("status").Data.(scheduler.Batch)
	if !ok || b.Plan != "history" || b.State != "running" || b.Blocked != "" || b.Attempt != attempt || b.Reference != "" || report("progress").Code != 200 {
		return ErrConflict
	}
	sessions, err := x.Inbox.HistorySessions(ctx, s)
	if err != nil {
		return err
	}
	var failed error
	active := true
	renew := func() bool { active = report("progress").Code == 200; return active }
	for _, sid := range sessions {
		if err := x.appendSession(ctx, s, sid, renew); err != nil {
			if !active || ctx.Err() != nil {
				return err
			}
			failed = err
		}
	}
	if failed != nil {
		return failed
	}
	if report("done").Code != 200 {
		return ErrConflict
	}
	return nil
}

func (x HistoryIndex) appendSession(ctx context.Context, s Scope, sid string, renew func() bool) error {
	key := []any{s.Ledger, s.Operator, s.Agent, sid}
	rows, err := x.Inbox.DB.Query(ctx, `SELECT message_id,conversation,turn FROM freehand_messages
 WHERE ledger=$1 AND operator_id=$2 AND agent=$3 AND native_session=$4 AND turn>0 AND reply IS NOT NULL
 ORDER BY turn`, key...)
	if err != nil {
		return err
	}
	source, err := pgx.CollectRows(rows, pgx.RowToStructByPos[HistoryHit])
	if err != nil {
		return err
	}
	var start int
	var digest string
	err = x.Inbox.DB.QueryRow(ctx, `SELECT turn,digest FROM freehand_history
 WHERE ledger=$1 AND operator_id=$2 AND agent=$3 AND native_session=$4
 ORDER BY turn DESC LIMIT 1`, key...).Scan(&start, &digest)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if start > len(source) {
		return ErrConflict
	}
	if start == len(source) {
		return nil
	}
	var cursor any
	if start > 0 {
		cursor = []any{start, digest}
	}
	approved := make([][2]string, len(source))
	for i, h := range source {
		if h.Turn != int64(i+1) {
			return ErrConflict
		}
		approved[i], err = x.approved(ctx, s, h)
		if err != nil {
			return err
		}
	}
	if !renew() {
		return ErrConflict
	}
	cmd := x.Inbox.Command(ctx, s.Agent)
	if cmd == nil {
		return ErrUnknown
	}
	payload, _ := json.Marshal(map[string]any{"history": sid, "cursor": cursor, "approved": approved})
	cmd.Stdin = bytes.NewReader(append(payload, '\n'))
	raw, err := cmd.Output()
	if err != nil {
		return ErrUnknown
	}
	var d delta
	if json.Unmarshal(raw, &d) != nil || len(d.Rows) != len(source)-start || len(d.Digest) != 64 {
		return ErrConflict
	}
	for i, h := range source {
		allowed, err := x.approved(ctx, s, h)
		if err != nil || allowed != approved[i] {
			return errSource
		}
		if i < start {
			continue
		}
		r := d.Rows[i-start]
		if r.Turn != h.Turn || r.Input < 0 || r.Output < 0 || allowed != [2]string{hashText(r.User), hashText(r.Assistant)} {
			return ErrConflict
		}
	}
	if !renew() {
		return ErrConflict
	}
	return pgx.BeginFunc(ctx, x.Inbox.DB, func(tx pgx.Tx) error {
		for i, r := range d.Rows {
			var checkpoint *string
			if i == len(d.Rows)-1 {
				checkpoint = &d.Digest
			}
			_, err := tx.Exec(ctx, `INSERT INTO freehand_history
 (ledger,operator_id,agent,native_session,turn,message_id,question,words,input_tokens,output_tokens,digest)
 VALUES($1,$2,$3,$4,$5,$6,$7,to_tsvector('simple',$7::text || ' ' || $8::text),$9,$10,$11)`,
				s.Ledger, s.Operator, s.Agent, sid, r.Turn, source[start+i].MessageID, r.User, r.Assistant, r.Input, r.Output, checkpoint)
			if err != nil {
				return err
			}
		}
		return nil
	})
}
