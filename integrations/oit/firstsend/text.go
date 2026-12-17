// Package firstsend records OIT delivery identities before any handoff.
package firstsend

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hansonyu183/oit-go/authority"
)

// Sources verifies references against the authenticated ledger at each use.
type Sources interface {
	ReceiptNumber(context.Context, authority.Actor, string, string) (string, error)
	CheckPayable(context.Context, authority.Actor) error
	ValidPayableFilter(string, time.Time) bool
}

type Request struct {
	ClientRequestID, ConversationID, Entry, Text string
	Context                                      Context
}

// Prepared stays in the trusted channel. Only Message may be handed to the Agent.
type Prepared struct {
	Message
	Actor     authority.Actor
	Attempted bool
}

// BeginDelivery commits the one-way transition before calling the Agent.
// After a crash or a lost response the only automatic action is a read.
func (p Prepared) BeginDelivery(ctx context.Context, db *sql.DB) (bool, error) {
	result, err := db.ExecContext(ctx, `UPDATE oit_channel.first_send SET attempted=true
 WHERE ledger=$1 AND operator_id=$2 AND message_id=$3 AND NOT attempted`, p.Actor.Ledger, p.Actor.Operator, p.MessageID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// Prepare requires a currently authenticated online actor. IDs and payload are immutable.
// An explicit conversation must already belong to this actor.
func Prepare(ctx context.Context, db *sql.DB, actor authority.Actor, r Request, sources Sources) (Prepared, error) {
	if strings.TrimSpace(r.ClientRequestID) == "" || (r.Entry != "chat" && r.Entry != "business") || strings.TrimSpace(r.Text) == "" || !utf8.ValidString(r.Text) {
		return Prepared{}, authority.ErrInvalidInput
	}
	if r.Context.Filters != nil {
		f := *r.Context.Filters
		day, err := time.Parse(time.DateOnly, f.DueThrough)
		if err != nil || !r.Context.validFilters(string(actor.Ledger)) || !sources.ValidPayableFilter(f.Supplier, day) {
			return Prepared{}, authority.ErrInvalidInput
		}
		if err := sources.CheckPayable(ctx, actor); err != nil {
			return Prepared{}, err
		}
		r.Context.Filters = &f
	}
	if rows := r.Context.Selection; rows != nil {
		if len(*rows) > MaxSelection || r.Context.Document != nil {
			return Prepared{}, authority.ErrInvalidInput
		}
		resolved := slices.Clone(*rows)
		if err := resolved.check(ctx, sources, actor); err != nil {
			return Prepared{}, err
		}
		r.Context.Selection = &resolved
	}
	var number *string
	if r.Context.Document != nil {
		doc := *r.Context.Document
		if !doc.valid(string(actor.Ledger)) {
			return Prepared{}, authority.ErrInvalidInput
		}
		if _, err := sources.ReceiptNumber(ctx, actor, "", doc.Number); err != nil {
			return Prepared{}, err
		}
		r.Context.Document = &doc
		number = &doc.Number
	}
	m := Prepared{Actor: actor}
	var saved []byte
	load := func() error {
		return db.QueryRowContext(ctx, `SELECT message_id::text,conversation_id,entry,fingerprint,attempted
 FROM oit_channel.first_send WHERE ledger=$1 AND operator_id=$2 AND client_request_id=$3`,
			actor.Ledger, actor.Operator, r.ClientRequestID).Scan(&m.MessageID, &m.ConversationID, &m.Entry, &saved, &m.Attempted)
	}
	err := load()
	entry := r.Entry
	if err == nil {
		entry = m.Entry
	}
	digest := fingerprint(entry, r.Text, r.Context)
	if errors.Is(err, sql.ErrNoRows) {
		var selection []byte
		if r.Context.Selection != nil {
			selection, err = json.Marshal(r.Context.Selection)
			if err != nil {
				return Prepared{}, err
			}
		}
		_, err = db.ExecContext(ctx, `INSERT INTO oit_channel.first_send
 (ledger,operator_id,client_request_id,conversation_id,entry,fingerprint,ab_number,ab_selection,payable_filters)
 SELECT $1,$2,$3,COALESCE(NULLIF($4,''),gen_random_uuid()::text),$5,$6,$7,$8,$9
 WHERE $4='' OR EXISTS (SELECT FROM oit_channel.first_send
 WHERE ledger=$1 AND operator_id=$2 AND conversation_id=$4)
 ON CONFLICT (ledger,operator_id,client_request_id) DO NOTHING`,
			actor.Ledger, actor.Operator, r.ClientRequestID, r.ConversationID, r.Entry, digest[:], number, selection, r.Context.Filters != nil)
		if err != nil {
			return Prepared{}, err
		}

		// A fresh statement sees the winner even after concurrent inserts.
		err = load()
	}
	if errors.Is(err, sql.ErrNoRows) {
		return Prepared{}, authority.ErrConflict
	}
	if err != nil {
		return Prepared{}, err
	}
	if m.Entry != entry {
		digest = fingerprint(m.Entry, r.Text, r.Context)
	}
	if (r.ConversationID != "" && r.ConversationID != m.ConversationID) || !bytes.Equal(saved, digest[:]) {
		return Prepared{}, authority.ErrConflict
	}
	m.Text = r.Text
	m.Context = r.Context
	return m, nil
}

func (s Selection) check(ctx context.Context, sources Sources, actor authority.Actor) error {
	for i, row := range s {
		if row.Type != "AB" || row.Ledger != string(actor.Ledger) || row.ID == "" {
			return authority.ErrInvalidInput
		}
		number, err := sources.ReceiptNumber(ctx, actor, row.ID, row.Number)
		if err != nil {
			return err
		}
		s[i].Number = number
	}
	if !s.valid(string(actor.Ledger)) {
		return authority.ErrInvalidInput
	}
	return nil
}
