// Package disclosure hands off approved fields between trusted host processes.
package disclosure

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os/exec"
	"strings"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Install only in a dedicated private host DB, separate from employee messages
// and platform approvals. The outbox never stores the source text or credentials.
const Schema = freehand.Schema + `
CREATE TABLE IF NOT EXISTS disclosure_outbox (
 request_id uuid PRIMARY KEY, route jsonb NOT NULL, commitment bytea NOT NULL
);`

// Route identifies one approved history turn. These are locators,
// never authority. The requester gets its own new session per request.
type Route struct {
	RequestID, TaskID, Responder string
	Conversation, MessageID      string
	Recipient                    freehand.Scope
}

// HistoryRelease is configured by the trusted responder. Source must be its
// authenticated history reader. Approved compares the live task, requester,
// exact turn and reviewed scope. Field extracts only that scope, without a model.
type HistoryRelease struct {
	Source   freehand.Inbox
	Approved func(context.Context, pgx.Tx, Route) error
	Field    func(Route, string) (string, error)
}

type Mailbox struct {
	platform, db *pgxpool.Pool
	release      HistoryRelease
	command      func(context.Context, string) *exec.Cmd
}

func New(platform, private *pgxpool.Pool, release HistoryRelease) (*Mailbox, error) {
	if platform == nil || private == nil || platform == private ||
		release.Source.DB == nil || release.Source.DB == private || release.Source.DB == platform ||
		release.Approved == nil || release.Field == nil || release.Source.Current == nil {
		return nil, governance.Forbidden
	}
	return &Mailbox{platform: platform, db: private, command: freehandhost.Command(platform), release: release}, nil
}

func (d *Mailbox) current(ctx context.Context, r Route) (string, error) {
	s, err := freehandhost.ResolveSelf(ctx, d.platform, oit.Identity{Ledger: r.Recipient.Ledger, Operator: r.Recipient.Operator})
	if err != nil || s != r.Recipient {
		return "", governance.Forbidden
	}
	approved := func(tx pgx.Tx) error { return d.release.Approved(ctx, tx, r) }
	if err = pgx.BeginFunc(ctx, d.platform, approved); err != nil {
		return "", err
	}
	source := d.release.Source
	current := source.Current
	source.Current = func(ctx context.Context, op, id, conversation string) (freehand.Scope, error) {
		owner, e := current(ctx, op, id, conversation)
		if e != nil || owner.Agent != r.Responder {
			return freehand.Scope{}, governance.Forbidden
		}
		return owner, nil
	}
	reply, err := source.Read(ctx, r.MessageID, r.Conversation)
	if err != nil {
		return "", err
	}
	// Source checks may involve remote I/O. Never hold approval locks across them.
	if err = pgx.BeginFunc(ctx, d.platform, approved); err != nil {
		return "", err
	}
	return d.release.Field(r, reply)
}

// Stage commits before acknowledging the producer. Duplicate stage calls
// cannot replace the original task, source, recipient or projected field.
func (d *Mailbox) Stage(ctx context.Context, r Route) error {
	var key pgtype.UUID
	if key.Scan(r.RequestID) != nil || key.String() != r.RequestID || r.TaskID == "" ||
		r.Responder == "" || r.Responder == r.Recipient.Agent || r.Conversation == "" || r.MessageID == "" {
		return freehand.ErrConflict
	}
	text, err := d.current(ctx, r)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return governance.Forbidden
	}
	digest := sha256.Sum256([]byte(text))
	tag, err := d.db.Exec(ctx, `INSERT INTO disclosure_outbox VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, r.RequestID, r, digest[:])
	if err != nil || tag.RowsAffected() == 1 {
		return err
	}
	err = d.db.QueryRow(ctx, `SELECT 1 FROM disclosure_outbox WHERE request_id=$1 AND route=$2 AND commitment=$3`, r.RequestID, r, digest[:]).Scan(nil)
	if errors.Is(err, pgx.ErrNoRows) {
		return freehand.ErrConflict
	}
	return err
}

// Ready is discovery, not a claim. Lost receipts are never queued again.
func (d *Mailbox) Ready(ctx context.Context) ([]string, error) {
	rows, err := d.db.Query(ctx, `SELECT request_id::text FROM disclosure_outbox o
 WHERE NOT EXISTS(SELECT FROM freehand_messages WHERE message_id=o.request_id::text)`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (d *Mailbox) open(ctx context.Context, id string) (freehand.Inbox, string, error) {
	var r Route
	var digest []byte
	err := d.db.QueryRow(ctx, `SELECT route,commitment FROM disclosure_outbox WHERE request_id=$1`, id).Scan(&r, &digest)
	if err != nil || r.RequestID != id {
		return freehand.Inbox{}, "", freehand.ErrUnknown
	}
	text, err := d.current(ctx, r)
	if err != nil {
		return freehand.Inbox{}, "", err
	}
	if got := sha256.Sum256([]byte(text)); !bytes.Equal(got[:], digest) {
		return freehand.Inbox{}, "", freehand.ErrConflict
	}
	b := freehand.Inbox{DB: d.db, Current: func(context.Context, string, string, string) (freehand.Scope, error) { return r.Recipient, nil }}
	b.Command = func(ctx context.Context, agent string) *exec.Cmd {
		cmd := d.command(ctx, agent)
		if cmd == nil {
			return nil
		}
		// Admission and installation may take time. Recheck after the durable
		// claim and immediately before execution, outside all transactions.
		now, e := d.current(ctx, r)
		if e != nil || now != text {
			return nil
		}
		return cmd
	}
	return b, text, nil
}

func (d *Mailbox) Deliver(ctx context.Context, id string) error {
	b, text, err := d.open(ctx, id)
	if err != nil {
		return err
	}
	return b.Deliver(ctx, freehand.Message{MessageID: id, ConversationID: id, Entry: "business", Text: text})
}

// Receipt returns completion only. Neither the model reply nor the private
// native session leaves the receiver. Unknown must be reconciled by original ID.
func (d *Mailbox) Receipt(ctx context.Context, id string) error {
	b, _, err := d.open(ctx, id)
	if err != nil {
		return err
	}
	_, err = b.Read(ctx, id, id)
	return err
}
