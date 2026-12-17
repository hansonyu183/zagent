package collaboration

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5"
)

// ApplySignedIntent uses only the host's dedicated collaboration public key.
// Neither the frozen display nor the key comes from the proof.
func ApplySignedIntent(ctx context.Context, tx pgx.Tx, expected Intent, key ed25519.PublicKey, proof string) error {
	return ApplyIntent(ctx, tx, expected, func() (Intent, error) {
		return verifyIntent(key, proof, expected.Shown, time.Now().Unix())
	})
}

// oit-go #263 v1 hashes length-prefixed UTF-8 fields, including empty departments.
func (r Request) digest() string {
	s := r.Scope
	h := sha256.New()
	for _, field := range []string{r.TaskID, r.Requester, r.Department, r.Responder, s.Origin, s.Purpose, s.Work, s.Data, s.Operation, s.Expected} {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
		h.Write([]byte(field))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func verifyIntent(key ed25519.PublicKey, proof string, shown Request, now int64) (Intent, error) {
	if len(key) != ed25519.PublicKeySize || len(proof) > 2048 || strings.ContainsAny(proof, "\r\n") {
		return Intent{}, governance.Forbidden
	}
	payload, sig, ok := strings.Cut(proof, ".")
	enc := base64.RawURLEncoding.Strict()
	signature, err := enc.DecodeString(sig)
	if !ok || err != nil || !ed25519.Verify(key, []byte(payload), signature) {
		return Intent{}, governance.Forbidden
	}
	var c struct {
		Aud, Purpose, Ledger, Operator, RequestID, Action, ShownSHA256 string
		Iat, Exp                                                       int64
	}
	raw, err := enc.DecodeString(payload)
	if err != nil || !utf8.Valid(raw) || json.Unmarshal(raw, &c) != nil ||
		c.Aud != "zagent.management" || c.Purpose != "oit.collaboration-decision.v1" ||
		c.Ledger == "" || c.Operator == "" || c.RequestID == "" ||
		(c.Action != "approved" && c.Action != "rejected" && c.Action != "revoked") ||
		c.Iat <= 0 || c.Iat > now || now >= c.Exp || c.Exp-c.Iat > 60 || c.ShownSHA256 != shown.digest() {
		return Intent{}, governance.Forbidden
	}
	return Intent{Employee: oit.Identity{Ledger: c.Ledger, Operator: c.Operator}, RequestID: c.RequestID, Action: c.Action, Shown: shown}, nil
}
