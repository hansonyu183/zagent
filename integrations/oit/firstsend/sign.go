package firstsend

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/hansonyu183/zagent/integrations/oit/authority"
	"github.com/hansonyu183/zagent/integrations/oit/signedproof"
)

// Sign never creates a mapping. It requires an online actor and a dedicated
// channel key. No client-selected Agent or confirmation key is used.
func Sign(ctx context.Context, db *sql.DB, key ed25519.PrivateKey, actor authority.Actor, purpose string, m Message, sources Sources) (string, error) {
	if len(key) != ed25519.PrivateKeySize {
		return "", authority.ErrUnavailable
	}
	digest, ok := m.binding(purpose, actor.Ledger)
	if !ok {
		return "", authority.ErrInvalidInput
	}
	if err := checkSources(ctx, db, actor, m.MessageID, m.ConversationID, digest, false, sources); err != nil {
		return "", err
	}
	now := time.Now().Unix()
	return signedproof.Sign(key, Claims{
		Audience: audience, Purpose: purpose, Ledger: actor.Ledger, Operator: actor.Operator,
		MessageID: m.MessageID, ConversationID: m.ConversationID, Fingerprint: digest, Issued: now, Expires: now + lifetime,
	})
}

// CheckAttempt checks the signed original IDs again at the receiver boundary.
// A prepared but unclaimed mapping cannot authorize a delivery or a read.
func CheckAttempt(ctx context.Context, db *sql.DB, actor authority.Actor, id, conversation string, sources Sources) error {
	return checkSources(ctx, db, actor, id, conversation, "", true, sources)
}

func checkSources(ctx context.Context, db *sql.DB, actor authority.Actor, id, conversation, digest string, attempted bool, sources Sources) error {
	var matches, payable bool
	var number sql.NullString
	var selection []byte
	err := db.QueryRowContext(ctx, `SELECT $5='' OR encode(fingerprint,'hex')=$5,ab_number,ab_selection,payable_filters FROM oit_channel.first_send
 WHERE ledger=$1 AND operator_id=$2 AND message_id::text=$3 AND conversation_id=$4 AND (NOT $6 OR attempted)`,
		actor.Ledger, actor.Operator, id, conversation, digest, attempted).Scan(&matches, &number, &selection, &payable)
	if errors.Is(err, sql.ErrNoRows) {
		return authority.ErrForbidden
	}
	if err != nil {
		return err
	}
	if !matches {
		return authority.ErrConflict
	}
	if payable {
		if err := sources.CheckPayable(ctx, actor); err != nil {
			return err
		}
	}
	if number.Valid {
		if _, err := sources.ReceiptNumber(ctx, actor, "", number.String); err != nil {
			return err
		}
	}
	if selection != nil {
		var rows Selection
		if json.Unmarshal(selection, &rows) != nil || !rows.valid(actor.Ledger) {
			return authority.ErrConflict
		}
		if err := rows.check(ctx, sources, actor); err != nil {
			return err
		}
	}
	return nil
}
