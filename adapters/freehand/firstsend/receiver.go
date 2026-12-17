// Package firstsend binds OIT employee proofs to private Freehand Inbox calls.
package firstsend

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Receiver is configured only by the trusted host. MessageKey must be
// provisioned separately from confirmation keys and incoming messages.
type Receiver struct {
	Inbox      freehand.Inbox
	Platform   *pgxpool.Pool
	MessageKey ed25519.PublicKey
	// Supply oit.CheckABReference from the trusted host. Nil denies document use.
	CheckABReference func(context.Context, oit.Binding, string, string) error
	CheckSource      func(ctx context.Context, scope freehand.Scope, purpose, messageID, conversationID string) error
}

// PayableCheck adapts the trusted host's checker to Inbox.CheckPayables.
// The binding comes exclusively from the current authenticated Inbox scope.
func PayableCheck(check func(context.Context, oit.Binding) error) func(context.Context, freehand.Scope) error {
	if check == nil {
		return nil
	}
	return func(ctx context.Context, s freehand.Scope) error {
		return check(ctx, oit.Binding{Agent: s.Agent, Identity: oit.Identity{Ledger: s.Ledger, Operator: s.Operator}})
	}
}

var denied = errors.New("invalid OIT message proof")

// Decode exact keys once at every level. The standard struct decoder folds
// case, ignores extras and overwrites duplicate keys.
func object(raw []byte, zeroOrOne bool, fields map[string]any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	for d.More() {
		token, err := d.Token()
		key, _ := token.(string)
		dst, ok := fields[key]
		if err != nil || !ok || d.Decode(dst) != nil {
			return false
		}
		delete(fields, key)
		if zeroOrOne && d.More() {
			return false
		}
	}
	_, err := d.Token()
	return err == nil && (zeroOrOne || len(fields) == 0) && d.Decode(new(any)) == io.EOF
}

func prepared(raw []byte) (freehand.Message, error) {
	var m freehand.Message
	var contextRaw, doc, selection, filters json.RawMessage
	if !utf8.Valid(raw) || !object(raw, false, map[string]any{
		"messageId": &m.MessageID, "conversationId": &m.ConversationID,
		"entry": &m.Entry, "text": &m.Text, "context": &contextRaw,
	}) || !object(contextRaw, true, map[string]any{"document": &doc, "selection": &selection, "filters": &filters}) {
		return m, denied
	}
	if filters != nil {
		var f freehand.PayableFilters
		if !object(filters, false, map[string]any{"ledger": &f.Ledger, "report": &f.Report, "supplier": &f.Supplier, "due_through": &f.DueThrough}) {
			return m, denied
		}
		m.Context.Filters = &f
	} else if selection != nil {
		var rows []json.RawMessage
		if json.Unmarshal(selection, &rows) != nil || rows == nil || len(rows) > freehand.MaxSelection {
			return m, denied
		}
		m.Context.Selection = make([]freehand.Selected, len(rows))
		for i, raw := range rows {
			d := &m.Context.Selection[i]
			if !object(raw, false, map[string]any{"ledger": &d.Ledger, "type": &d.Type, "number": &d.Number, "id": &d.ID}) {
				return m, denied
			}
		}
	} else if doc != nil {
		var d freehand.Document
		if !object(doc, false, map[string]any{"ledger": &d.Ledger, "type": &d.Type, "number": &d.Number}) {
			return m, denied
		}
		m.Context.Document = &d
	}
	return m, nil
}

func (r Receiver) DeliverPrepared(ctx context.Context, raw []byte, proof string) error {
	m, err := prepared(raw)
	if err != nil {
		return err
	}
	digest := m.Fingerprint()
	b, err := r.authorized(proof, "deliver", m.MessageID, m.ConversationID, hex.EncodeToString(digest[:]))
	if err != nil {
		return err
	}
	return b.Deliver(ctx, m)
}

func (r Receiver) Read(ctx context.Context, id, conversation, proof string) (string, error) {
	b, err := r.authorized(proof, "read", id, conversation, "")
	if err != nil {
		return "", err
	}
	return b.Read(ctx, id, conversation)
}

// bind is private. The caller must authenticate who and restrict the operation.
func (r Receiver) bind(who oit.Identity) freehand.Inbox {
	b := r.Inbox
	b.CheckAB = func(ctx context.Context, s freehand.Scope, number string) error {
		if r.CheckABReference == nil {
			return denied
		}
		return r.CheckABReference(ctx, oit.Binding{Agent: s.Agent, Identity: who}, s.Ledger, number)
	}
	b.Current = func(ctx context.Context, op, mid, cid string) (freehand.Scope, error) {
		s, err := freehandhost.ResolveSelf(ctx, r.Platform, who)
		if err != nil {
			return freehand.Scope{}, err
		}
		return s, r.CheckSource(ctx, s, op, mid, cid)
	}
	return b
}

// RunHistoryBatch consumes a trusted employee's scheduled claim after local
// admission. The bound Inbox never leaves the private history operation.
func (r Receiver) RunHistoryBatch(ctx context.Context, who oit.Identity, id int64, attempt int, permit freehand.HistoryPermit) error {
	if r.Platform == nil || r.CheckSource == nil {
		return denied
	}
	owner, err := freehandhost.ResolveSelf(ctx, r.Platform, who)
	if err != nil {
		return err
	}
	index := freehand.HistoryIndex{Inbox: r.bind(who), Permit: permit}
	return index.RunBatch(ctx, scheduler.Queue{DB: r.Platform}, owner, id, attempt)
}

func (r Receiver) authorized(proof, purpose, id, conversation, digest string) (freehand.Inbox, error) {
	who, err := verify(r.MessageKey, proof, purpose, id, conversation, digest, time.Now().Unix())
	if err != nil || r.Platform == nil || r.CheckSource == nil {
		return freehand.Inbox{}, denied
	}
	b := r.bind(who)
	current := b.Current
	b.Current = func(ctx context.Context, op, mid, cid string) (freehand.Scope, error) {
		if op != purpose || mid != id || cid != conversation {
			return freehand.Scope{}, denied
		}
		return current(ctx, op, mid, cid)
	}
	return b, nil
}

func verify(key ed25519.PublicKey, proof, purpose, id, conversation, digest string, now int64) (oit.Identity, error) {
	if len(key) != ed25519.PublicKeySize || len(proof) > 2048 || strings.ContainsAny(proof, "\r\n") {
		return oit.Identity{}, denied
	}
	payload, encoded, ok := strings.Cut(proof, ".")
	enc := base64.RawURLEncoding.Strict()
	signature, err := enc.DecodeString(encoded)
	if !ok || err != nil || !ed25519.Verify(key, []byte(payload), signature) {
		return oit.Identity{}, denied
	}
	raw, err := enc.DecodeString(payload)
	var c struct {
		Aud, Purpose, Ledger, Operator, MessageID, ConversationID string
		Fingerprint                                               json.RawMessage
		Iat, Exp                                                  int64
	}
	if err != nil || json.Unmarshal(raw, &c) != nil || c.Aud != "zagent.freehand" || c.Purpose != purpose ||
		c.Ledger == "" || c.Operator == "" || id == "" || c.MessageID != id || conversation == "" || c.ConversationID != conversation ||
		c.Iat <= 0 || c.Iat > now || now >= c.Exp || c.Exp-c.Iat > 60 {
		return oit.Identity{}, denied
	}
	switch purpose {
	case "deliver":
		var signed string
		if json.Unmarshal(c.Fingerprint, &signed) != nil || signed != digest {
			return oit.Identity{}, denied
		}
	case "read":
		if c.Fingerprint != nil {
			return oit.Identity{}, denied
		}
	default:
		return oit.Identity{}, denied
	}
	return oit.Identity{Ledger: c.Ledger, Operator: c.Operator}, nil
}
