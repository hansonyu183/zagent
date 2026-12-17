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
	"github.com/jackc/pgx/v5/pgxpool"
)

// Receiver is configured only by the trusted host. MessageKey must be
// provisioned separately from confirmation keys and incoming messages.
type Receiver struct {
	Inbox       freehand.Inbox
	Platform    *pgxpool.Pool
	MessageKey  ed25519.PublicKey
	CheckSource func(ctx context.Context, scope freehand.Scope, purpose, messageID, conversationID string) error
}

var denied = errors.New("invalid OIT message proof")

func (r Receiver) DeliverPrepared(ctx context.Context, raw []byte, proof string) error {
	var m freehand.Message
	fields := map[string]any{
		"messageId": &m.MessageID, "conversationId": &m.ConversationID,
		"entry": &m.Entry, "text": &m.Text, "context": &m.Context,
	}
	invalid := errors.New("invalid prepared text message")
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') || !utf8.Valid(raw) {
		return invalid
	}
	// Match exact keys once. The standard struct decoder folds case and
	// silently replaces duplicate fields.
	for d.More() {
		token, err := d.Token()
		key, _ := token.(string)
		dst, ok := fields[key]
		if err != nil || !ok || d.Decode(dst) != nil {
			return invalid
		}
		delete(fields, key)
	}
	if _, err := d.Token(); err != nil || len(fields) != 0 || m.Context == nil || d.Decode(new(any)) != io.EOF {
		return invalid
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

// Bind Current on a value copy. Concurrent calls must not share a verified identity.
func (r Receiver) authorized(proof, purpose, id, conversation, digest string) (freehand.Inbox, error) {
	who, err := verify(r.MessageKey, proof, purpose, id, conversation, digest, time.Now().Unix())
	if err != nil || r.Platform == nil || r.CheckSource == nil {
		return freehand.Inbox{}, denied
	}
	r.Inbox.Current = func(ctx context.Context, op, mid, cid string) (freehand.Scope, error) {
		if op != purpose || mid != id || cid != conversation {
			return freehand.Scope{}, denied
		}
		s, err := freehandhost.ResolveSelf(ctx, r.Platform, who)
		if err != nil {
			return freehand.Scope{}, err
		}
		return s, r.CheckSource(ctx, s, op, mid, cid)
	}
	return r.Inbox, nil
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
