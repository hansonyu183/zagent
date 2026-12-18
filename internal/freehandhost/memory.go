package freehandhost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/memory"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Syncer mirrors sandbox-native memory into the platform database after
// turns and on a fixed cadence, seals entries whose business sources are no
// longer accessible for the owning identity and writes the seal flags back to
// the workspace store so the sandbox-side search hides them too. Sync must
// not run concurrently with a turn of the same agent: the trusted host runs
// it from the completion notification and from its own ticker between turns.
type Syncer struct {
	Platform *pgxpool.Pool // platform database (memory mirror, agents)
	Private  *pgxpool.Pool // private inbox database (turns, provenance)
	Socket   string        // dedicated Docker socket
	// Live checks against the current authority, wired by the trusted host.
	CheckAB       func(context.Context, freehand.Scope, string) error
	CheckPayables func(context.Context, freehand.Scope) error
}

var errNoSandbox = errors.New("sandbox unavailable")

type nativeStore struct {
	Version int           `json:"version"`
	Next    int           `json:"next"`
	Entries []nativeEntry `json:"entries"`
}

type nativeEntry struct {
	ID       string `json:"id"`
	Content  string `json:"content"`
	Session  string `json:"session"`
	Sealed   bool   `json:"sealed"`
	Revision int    `json:"revision"`
	Created  string `json:"created"`
	Updated  string `json:"updated"`
	History  []struct {
		Revision int    `json:"revision"`
		Content  string `json:"content"`
		At       string `json:"at"`
	} `json:"history"`
}

func parseTime(value string) time.Time {
	t, _ := time.Parse(time.RFC3339, value)
	return t
}

// pull reads the workspace store through the container boundary. A missing
// store simply means the agent has not remembered anything yet.
func (s Syncer) pull(ctx context.Context, container, dir string) (nativeStore, error) {
	var store nativeStore
	src := filepath.Join(dir, "memory.json")
	cmd := exec.CommandContext(ctx, "docker", "-H", "unix://"+s.Socket, "cp", container+":/workspace/.freehand/memory.json", src)
	if err := cmd.Run(); err != nil {
		if _, statErr := os.Stat(src); statErr != nil {
			return store, nil
		}
		return store, err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return store, err
	}
	if len(data) == 0 {
		return nativeStore{Version: 1, Next: 1}, nil
	}
	if err := json.Unmarshal(data, &store); err != nil || store.Version != 1 {
		return store, memory.Invalid
	}
	return store, nil
}

// provenance locates the directive turn that produced an entry, in the
// private inbox database. Directive turns carry the memory id the platform
// stamped at completion.
func (s Syncer) provenance(ctx context.Context, agent string) func(context.Context, string) (memory.Provenance, bool, error) {
	return func(ctx context.Context, id string) (memory.Provenance, bool, error) {
		var p memory.Provenance
		var selection []byte
		var number string
		err := s.Private.QueryRow(ctx, `SELECT m.ledger,m.operator_id,m.message_id,m.conversation,m.turn,
 coalesce(m.ab_number,''),coalesce(m.ab_selection::text,'[]'),m.payable_filters
 FROM freehand_messages m
 WHERE m.agent=$1 AND m.kind='directive' AND m.memory_id=$2
 ORDER BY m.turn DESC LIMIT 1`, agent, id).Scan(&p.Ledger, &p.Operator, &p.MessageID, &p.Conversation, &p.Turn, &number, &selection, &p.Sources.Payable)
		if errors.Is(err, pgx.ErrNoRows) {
			return p, false, nil
		}
		if err != nil {
			return p, false, err
		}
		if number != "" {
			p.Sources.Numbers = append(p.Sources.Numbers, number)
		}
		if selection != nil {
			var rows []struct {
				Number string `json:"number"`
			}
			if err := json.Unmarshal(selection, &rows); err != nil {
				return p, false, err
			}
			for _, row := range rows {
				if row.Number != "" {
					p.Sources.Numbers = append(p.Sources.Numbers, row.Number)
				}
			}
		}
		return p, true, nil
	}
}

// Sync runs one pass for one agent.
func (s Syncer) Sync(ctx context.Context, agent string) (memory.Stats, error) {
	var stats memory.Stats
	if s.Platform == nil || s.Private == nil || s.Socket == "" {
		return stats, errNoSandbox
	}
	container, code := sandbox.OwnedID(ctx, s.Socket, agent)
	if code != 200 {
		return stats, errNoSandbox
	}
	// A stopped sandbox must not masquerade as an empty store: refuse to
	// sync rather than mirroring mass deletion.
	if env, state := sandbox.EnvironmentOf(ctx, s.Socket, container); state != 200 || !env.Running {
		return stats, errNoSandbox
	}
	dir, err := os.MkdirTemp("", "zagent-memory-*")
	if err != nil {
		return stats, err
	}
	defer os.RemoveAll(dir)
	store, err := s.pull(ctx, container, dir)
	if err != nil {
		return stats, err
	}
	native := make([]memory.NativeEntry, 0, len(store.Entries))
	for _, e := range store.Entries {
		entry := memory.NativeEntry{
			ID: e.ID, Content: e.Content, Session: e.Session,
			Sealed: e.Sealed, Revision: e.Revision,
			Created: parseTime(e.Created), Updated: parseTime(e.Updated),
		}
		for _, h := range e.History {
			entry.History = append(entry.History, memory.Revision{
				Revision: h.Revision, Content: h.Content, At: parseTime(h.At),
			})
		}
		native = append(native, entry)
	}
	stats, err = memory.Store{DB: s.Platform}.Apply(ctx, agent, native, s.provenance(ctx, agent))
	if err != nil {
		return stats, err
	}
	sealed, err := s.seal(ctx, agent)
	if err != nil {
		return stats, err
	}
	stats.Sealed = sealed
	if sealed > 0 || stats.Refused > 0 {
		if err := s.writeBack(ctx, agent, container, store); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

// seal re-checks every visible entry against the current authority for the
// owning identity and flips flags that changed. An agent without sources
// stays unsealed; sources it cannot verify are sealed.
func (s Syncer) seal(ctx context.Context, agent string) (int, error) {
	scope := freehand.Scope{Agent: agent}
	err := s.Platform.QueryRow(ctx, `SELECT coalesce(ledger,''),coalesce(operator,'') FROM gov_agents WHERE id=$1`, agent).Scan(&scope.Ledger, &scope.Operator)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	rows, err := s.Platform.Query(ctx, `SELECT id,sources::text,sealed FROM memory_entries
 WHERE agent=$1 AND NOT deleted`, agent)
	if err != nil {
		return 0, err
	}
	type row struct {
		id      string
		sources memory.SourceRef
		sealed  bool
	}
	var pending []row
	for rows.Next() {
		var r row
		var raw []byte
		if err := rows.Scan(&r.id, &raw, &r.sealed); err != nil {
			rows.Close()
			return 0, err
		}
		if err := json.Unmarshal(raw, &r.sources); err != nil {
			rows.Close()
			return 0, err
		}
		pending = append(pending, r)
	}
	rows.Close()
	changed := 0
	for _, r := range pending {
		sealed := false
		if len(r.sources.Numbers) > 0 || r.sources.Payable {
			if scope.Ledger == "" || scope.Operator == "" {
				sealed = true
			} else {
				for _, number := range r.sources.Numbers {
					if s.CheckAB == nil || s.CheckAB(ctx, scope, number) != nil {
						sealed = true
						break
					}
				}
				if !sealed && r.sources.Payable && (s.CheckPayables == nil || s.CheckPayables(ctx, scope) != nil) {
					sealed = true
				}
			}
		}
		if sealed != r.sealed {
			if _, err := s.Platform.Exec(ctx, `UPDATE memory_entries SET sealed=$3,updated=now()
 WHERE agent=$1 AND id=$2`, agent, r.id, sealed); err != nil {
				return changed, err
			}
			changed++
		}
	}
	return changed, nil
}

// writeBack pushes the current seal flags into the workspace store so the
// sandbox-side directive search and future syncs agree with the platform.
// Quarantined credentials stay sealed even when the platform row holds no
// content to copy the flag from.
func (s Syncer) writeBack(ctx context.Context, agent, container string, store nativeStore) error {
	flags := map[string]bool{}
	rows, err := s.Platform.Query(ctx, `SELECT id,sealed FROM memory_entries WHERE agent=$1`, agent)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var sealed bool
		if err := rows.Scan(&id, &sealed); err != nil {
			rows.Close()
			return err
		}
		flags[id] = sealed
	}
	rows.Close()
	dirty := false
	entries := store.Entries
	for i := range entries {
		sealed := flags[entries[i].ID] || memory.Suspicious(entries[i].Content)
		if entries[i].Sealed != sealed {
			entries[i].Sealed = sealed
			dirty = true
		}
	}
	if !dirty {
		return nil
	}
	data, err := json.Marshal(nativeStore{Version: 1, Next: store.Next, Entries: entries})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "zagent-memory-write-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return exec.CommandContext(ctx, "docker", "-H", "unix://"+s.Socket, "cp", tmp.Name(), container+":/workspace/.freehand/memory.json").Run()
}
