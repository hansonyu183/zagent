package memory

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Apply mirrors one pass of the sandbox store into the platform database.
// provenance resolves the platform turn that produced an entry; when found
// is false the prior provenance values are kept. Sealing against current
// source permissions is a separate pass done by the trusted host, which
// owns the live check callbacks.
func (st Store) Apply(ctx context.Context, agent string, native []NativeEntry,
	provenance func(context.Context, string) (Provenance, bool, error),
) (Stats, error) {
	var stats Stats
	seen := make(map[string]bool, len(native))
	for _, n := range native {
		stats.Scan++
		if n.ID == "" || n.Content == "" {
			continue
		}
		seen[n.ID] = true
		if Suspicious(n.Content) {
			// Quarantine: never let credential-shaped content rest in the
			// platform mirror, and seal the sandbox copy on write-back.
			stats.Refused++
			_, err := st.DB.Exec(ctx, `INSERT INTO memory_entries(agent,id,content,revision,sealed,deleted)
 VALUES($1,$2,'',1,true,false)
 ON CONFLICT (agent,id) DO UPDATE SET content='',sealed=true,updated=now()`, agent, n.ID)
			if err != nil {
				return stats, err
			}
			continue
		}
		var oldRev int
		var oldContent string
		var deleted bool
		err := st.DB.QueryRow(ctx, `SELECT revision,content,deleted FROM memory_entries
 WHERE agent=$1 AND id=$2`, agent, n.ID).Scan(&oldRev, &oldContent, &deleted)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return stats, err
		}
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			_, err = st.DB.Exec(ctx, `INSERT INTO memory_entries(agent,id,content,revision,session,created,updated)
 VALUES($1,$2,$3,$4,$5,$6,$6)`, agent, n.ID, n.Content, n.Revision, n.Session, n.Updated)
			if err != nil {
				return stats, err
			}
			stats.Added++
		case n.Revision > oldRev:
			// Preserve the superseded content as one step of history for
			// this important change, then advance the mirror.
			if _, err = st.DB.Exec(ctx, `INSERT INTO memory_history(agent,id,revision,content)
 VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, agent, n.ID, oldRev, oldContent); err != nil {
				return stats, err
			}
			if _, err = st.DB.Exec(ctx, `UPDATE memory_entries SET content=$3,revision=$4,session=$5,
 updated=$6,deleted=false WHERE agent=$1 AND id=$2`, agent, n.ID, n.Content, n.Revision, n.Session, n.Updated); err != nil {
				return stats, err
			}
			stats.Changed++
		case deleted:
			_, err = st.DB.Exec(ctx, `UPDATE memory_entries SET deleted=false,updated=$3
 WHERE agent=$1 AND id=$2`, agent, n.ID, n.Updated)
			if err != nil {
				return stats, err
			}
		}
		// The sandbox keeps bounded per-entry history so one sync pass can
		// preserve every important change, even the first one.
		for _, h := range n.History {
			if _, err := st.DB.Exec(ctx, `INSERT INTO memory_history(agent,id,revision,content,at)
 VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, agent, n.ID, h.Revision, h.Content, h.At); err != nil {
				return stats, err
			}
		}
		if p, ok, err := provenance(ctx, n.ID); err != nil {
			return stats, err
		} else if ok {
			sources, _ := json.Marshal(p.Sources)
			_, err := st.DB.Exec(ctx, `UPDATE memory_entries SET ledger=$3,operator_id=$4,
 message_id=$5,conversation=$6,turn=$7,sources=$8
 WHERE agent=$1 AND id=$2`, agent, n.ID, p.Ledger, p.Operator, p.MessageID, p.Conversation, p.Turn, sources)
			if err != nil {
				return stats, err
			}
		}
	}
	// Entries absent from the sandbox store are user-deleted: keep the row
	// and its history, stop serving it.
	tag, err := st.DB.Exec(ctx, `UPDATE memory_entries SET deleted=true,updated=now()
 WHERE agent=$1 AND NOT deleted AND id <> ALL($2)`, agent, seenKeys(seen))
	if err != nil {
		return stats, err
	}
	stats.Deleted = int(tag.RowsAffected())
	return stats, nil
}

func seenKeys(seen map[string]bool) []string {
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	return keys
}
