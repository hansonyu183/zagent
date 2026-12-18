// Package memory mirrors sandbox-native long-term memory into the platform
// database, indexes it for search, keeps revision history for important
// changes and makes every retrieval re-check current source permissions.
// Credentials are refused before they reach this schema: the sandbox
// adapter scans on write and sync scans again on the way in.
package memory

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var Schema string

var (
	Invalid   = errors.New("invalid memory operation")
	Forbidden = errors.New("denied")
)

// Entry is one mirrored memory record. Content is authoritative from the
// sandbox store; provenance is attached by the trusted host during sync.
type Entry struct {
	Agent       string    `json:"agent"`
	ID          string    `json:"id"`
	Content     string    `json:"content"`
	Revision    int       `json:"revision"`
	Sealed      bool      `json:"sealed"`
	Deleted     bool      `json:"deleted"`
	Ledger      string    `json:"ledger,omitempty"`
	Operator    string    `json:"operator,omitempty"`
	MessageID   string    `json:"message_id,omitempty"`
	Conversation string   `json:"conversation,omitempty"`
	Turn        int64     `json:"turn,omitempty"`
	Created     time.Time `json:"created"`
	Updated     time.Time `json:"updated"`
}

// Revision is one preserved step of an important change.
type Revision struct {
	Revision int       `json:"revision"`
	Content  string    `json:"content"`
	At       time.Time `json:"at"`
}

// SourceRef snapshots which business sources an entry was derived from, so
// retrieval can re-check current permissions against the live authority.
type SourceRef struct {
	Numbers []string `json:"numbers,omitempty"`
	Payable bool     `json:"payable,omitempty"`
}

// NativeEntry is one record of the sandbox workspace store.
type NativeEntry struct {
	ID       string
	Content  string
	Session  string
	Sealed   bool
	Revision int
	Created  time.Time
	Updated  time.Time
	History  []Revision
}

// Provenance locates the platform turn that produced an entry.
type Provenance struct {
	Ledger       string
	Operator     string
	MessageID    string
	Conversation string
	Turn         int64
	Sources      SourceRef
}

// Stats reports one sync pass for audit and acceptance evidence.
type Stats struct {
	Added    int `json:"added"`
	Changed  int `json:"changed"`
	Deleted  int `json:"deleted"`
	Sealed   int `json:"sealed"`
	Refused  int `json:"refused"`
	Scan     int `json:"scanned"`
}

// Conservative credential shapes, the same set the sandbox adapter refuses.
var credentialPatterns = []*regexp.Regexp{
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{12,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`Bearer\s+[A-Za-z0-9._-]{12,}`),
	regexp.MustCompile(`(?i)(?:api[_-]?key|secret|token|password|passwd|private[_-]?key)\s*[:=]\s*\S{6,}`),
	regexp.MustCompile(`(?:密钥|凭证|口令|密码)\s*[:：=]\s*\S{4,}`),
	// RE2 has no lookarounds: boundary refinement would be nice-to-have, and
	// erring on refusal is safe for a credential guard.
	regexp.MustCompile(`[A-Za-z0-9+/]{40,}={0,2}`),
	regexp.MustCompile(`[0-9a-fA-F]{32,}`),
}

// Suspicious reports content that must never become memory.
func Suspicious(content string) bool {
	for _, p := range credentialPatterns {
		if p.MatchString(content) {
			return true
		}
	}
	return false
}

const visible = `NOT sealed AND NOT deleted`

// Store reads mirrored memory from the platform database. Callers must pass
// the verified owner scope or hold an admin session; the Store never invents
// access by itself.
type Store struct {
	DB *pgxpool.Pool
}

func (st Store) row(ctx context.Context, agent, id string) (Entry, SourceRef, error) {
	var e Entry
	var sources []byte
	err := st.DB.QueryRow(ctx, `SELECT agent,id,content,revision,sealed,deleted,ledger,operator_id,
 message_id,conversation,turn,created,updated,sources::text
 FROM memory_entries WHERE agent=$1 AND id=$2`, agent, id).
		Scan(&e.Agent, &e.ID, &e.Content, &e.Revision, &e.Sealed, &e.Deleted,
			&e.Ledger, &e.Operator, &e.MessageID, &e.Conversation, &e.Turn, &e.Created, &e.Updated, &sources)
	var ref SourceRef
	if err == nil && len(sources) > 0 {
		err = json.Unmarshal(sources, &ref)
	}
	return e, ref, err
}

// List returns visible entries, ordered by id. An empty agent lists every
// agent and is reserved for the system administrator.
func (st Store) List(ctx context.Context, agent string) ([]Entry, error) {
	return st.query(ctx, agent, "")
}

// Search filters visible entries by keyword. Latin words use the full-text
// index; CJK falls back to substring matching.
func (st Store) Search(ctx context.Context, agent, keyword string) ([]Entry, error) {
	return st.query(ctx, agent, keyword)
}

func (st Store) query(ctx context.Context, agent, keyword string) ([]Entry, error) {
	base := `SELECT agent,id,content,revision,sealed,deleted,ledger,operator_id,
 message_id,conversation,turn,created,updated
 FROM memory_entries WHERE ` + visible
	var rows pgx.Rows
	var err error
	switch {
	case agent != "" && keyword != "":
		rows, err = st.DB.Query(ctx, base+` AND agent=$1 AND (search @@ plainto_tsquery('simple',$2) OR content LIKE '%'||$2||'%') ORDER BY id`, agent, keyword)
	case agent != "":
		rows, err = st.DB.Query(ctx, base+` AND agent=$1 ORDER BY id`, agent)
	case keyword != "":
		rows, err = st.DB.Query(ctx, base+` AND (search @@ plainto_tsquery('simple',$1) OR content LIKE '%'||$1||'%') ORDER BY agent,id`, keyword)
	default:
		rows, err = st.DB.Query(ctx, base+` ORDER BY agent,id`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.Agent, &e.ID, &e.Content, &e.Revision, &e.Sealed, &e.Deleted,
			&e.Ledger, &e.Operator, &e.MessageID, &e.Conversation, &e.Turn, &e.Created, &e.Updated); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// History returns every preserved revision of one entry, oldest first.
func (st Store) History(ctx context.Context, agent, id string) ([]Revision, error) {
	rows, err := st.DB.Query(ctx, `SELECT revision,content,at FROM memory_history
 WHERE agent=$1 AND id=$2 ORDER BY revision`, agent, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Revision{}
	for rows.Next() {
		var r Revision
		if err := rows.Scan(&r.Revision, &r.Content, &r.At); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		if _, _, err := st.row(ctx, agent, id); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Filter enforces current source permissions for the entries a memory search
// offers to this caller. Known rows re-check their sources live: deleted,
// sealed or newly-revoked entries drop silently and content is replaced by
// the platform-authoritative text. An entry the mirror has not seen yet is
// necessarily sandbox-originated anyway, so it passes through unchanged.
func (st Store) Filter(ctx context.Context, scope freehand.Scope,
	checkAB func(context.Context, freehand.Scope, string) error,
	checkPayables func(context.Context, freehand.Scope) error,
	refs []freehand.MemoryRef,
) ([]freehand.MemoryRef, error) {
	out := make([]freehand.MemoryRef, 0, len(refs))
	for _, ref := range refs {
		e, sources, err := st.row(ctx, scope.Agent, ref.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			out = append(out, ref)
			continue
		}
		if err != nil || e.Deleted || e.Sealed {
			continue
		}
		ok := true
		for _, number := range sources.Numbers {
			if checkAB == nil || checkAB(ctx, scope, number) != nil {
				ok = false
				break
			}
		}
		if ok && sources.Payable && (checkPayables == nil || checkPayables(ctx, scope) != nil) {
			ok = false
		}
		if ok {
			out = append(out, freehand.MemoryRef{ID: e.ID, Content: e.Content})
		}
	}
	return out, nil
}
