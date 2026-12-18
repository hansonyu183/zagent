package firstsend

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/hansonyu183/zagent/integrations/oit/signedproof"
)

type Document struct {
	Ledger string `json:"ledger"`
	Type   string `json:"type"`
	Number string `json:"number"`
}

type Selected struct {
	Document
	ID string `json:"id"`
}

type Selection []Selected

// Match the business page's ordered batch of distinct native voucher IDs.
const MaxSelection = 50

func (s Selection) valid(ledger string) bool {
	if len(s) == 0 || len(s) > MaxSelection {
		return false
	}
	seen := make(map[string]bool, len(s))
	for _, row := range s {
		id, err := strconv.ParseInt(row.ID, 10, 32)
		if !row.valid(ledger) || err != nil || id <= 0 || strconv.FormatInt(id, 10) != row.ID || seen[row.ID] {
			return false
		}
		seen[row.ID] = true
	}
	return true
}

// PayableFilters represents two explicitly enabled browser ds_012 parameters.
// No report expression, unchecked default or execution token is carried.
type PayableFilters struct {
	Ledger     string `json:"ledger"`
	Report     string `json:"report"`
	Supplier   string `json:"supplier"`
	DueThrough string `json:"due_through"`
}

type Context struct {
	Filters   *PayableFilters `json:"filters,omitempty"`
	Selection *Selection      `json:"selection,omitempty"`
	Document  *Document       `json:"document,omitempty"`
}

func (c Context) validFilters(ledger string) bool {
	f := c.Filters
	return f == nil || (c.Document == nil && c.Selection == nil && f.Ledger == ledger && f.Report == "ds_012" &&
		f.Supplier != "" && !strings.ContainsRune(f.Supplier, 0) && f.DueThrough != "" && !strings.ContainsRune(f.DueThrough, 0))
}

func (d Document) valid(ledger string) bool {
	return d.Ledger == ledger && d.Type == "AB" && d.Number != "" && !strings.ContainsRune(d.Number, 0)
}

type Message struct {
	MessageID      string  `json:"messageId"`
	ConversationID string  `json:"conversationId"`
	Entry          string  `json:"entry"`
	Text           string  `json:"text"`
	Context        Context `json:"context"`
}

// Preserve #97 text bytes. The AB domain prefix cannot be a plain entry.
func fingerprint(entry, text string, refs Context) [32]byte {
	if f := refs.Filters; f != nil {
		fields := []string{"oit.filters.v1", entry, f.Ledger, f.Report, f.Supplier, f.DueThrough, text}
		return sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	}
	if refs.Selection != nil {
		rows := *refs.Selection
		fields := []string{"oit.ab.selection.v1", entry, strconv.Itoa(len(rows))}
		for _, row := range rows {
			fields = append(fields, row.Ledger, row.Type, row.ID, row.Number)
		}
		return sha256.Sum256([]byte(strings.Join(append(fields, text), "\x00")))
	}
	if doc := refs.Document; doc != nil {
		return sha256.Sum256([]byte("oit.ab.v1\x00" + entry + "\x00" + doc.Ledger + "\x00AB\x00" + doc.Number + "\x00" + text))
	}
	return sha256.Sum256([]byte(entry + "\x00" + text))
}

const (
	Deliver  = "deliver"
	Read     = "read"
	audience = "zagent.freehand"
	lifetime = 60
)

type Claims struct {
	Audience       string `json:"aud"`
	Purpose        string `json:"purpose"`
	Ledger         string `json:"ledger"`
	Operator       string `json:"operator"`
	MessageID      string `json:"messageId"`
	ConversationID string `json:"conversationId"`
	Fingerprint    string `json:"fingerprint,omitempty"`
	Issued         int64  `json:"iat"`
	Expires        int64  `json:"exp"`
}

// A read carries only IDs. A delivery binds the exact text and original entry.
func (m Message) binding(purpose, ledger string) (string, bool) {
	switch purpose {
	case Deliver:
		if !m.Context.validFilters(ledger) || (m.Entry != "chat" && m.Entry != "business") || (m.Context.Document != nil && !m.Context.Document.valid(ledger)) {
			return "", false
		}
		if s := m.Context.Selection; s != nil && (m.Context.Document != nil || !s.valid(ledger)) {
			return "", false
		}
		d := fingerprint(m.Entry, m.Text, m.Context)
		return hex.EncodeToString(d[:]), true
	case Read:
		return "", m.Entry == "" && m.Text == "" && m.Context == (Context{})
	default:
		return "", false
	}
}

var errInvalid = errors.New("invalid OIT message proof")

// Verify takes the actual operation and message from C, not from proof claims.
// C must still resolve the current user Agent and recheck source permissions.
func Verify(key ed25519.PublicKey, proof, purpose string, m Message, now time.Time) (Claims, error) {
	var c Claims
	if !signedproof.Decode(key, proof, &c) {
		return Claims{}, errInvalid
	}
	digest, ok := m.binding(purpose, c.Ledger)
	if !ok || c.Audience != audience || c.Purpose != purpose ||
		c.Ledger == "" || c.Operator == "" || c.MessageID == "" || c.MessageID != m.MessageID ||
		c.ConversationID == "" || c.ConversationID != m.ConversationID || c.Fingerprint != digest ||
		c.Issued <= 0 || c.Issued > now.Unix() || c.Expires <= now.Unix() || c.Expires-c.Issued > lifetime {
		return Claims{}, errInvalid
	}
	return c, nil
}
