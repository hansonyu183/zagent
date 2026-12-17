package freehand

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// DeliverPrepared accepts only the JSON emitted by oit-go firstsend.Message.
// The host supplies Current separately. No transport or identity is inferred.
func (b Inbox) DeliverPrepared(ctx context.Context, raw []byte) error {
	var m Message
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
	return b.Deliver(ctx, m)
}
