// Package local probes the trusted in-process receiver. It provides no transport.
package local

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os/exec"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Host struct {
	Receiver firstsend.Receiver
	// CheckEntry checks current channel policy without a message or a proof.
	// It cannot replace the receiver's per-message CheckSource.
	CheckEntry func(context.Context, freehand.Scope) error
}

var unavailable = errors.New("local Freehand entry unavailable")

// Probe accepts only an authenticated employee identity. Only a verified
// sleeping target returns nil, nil. Reprobe after wake. Never cache the result.
func (h Host) Probe(ctx context.Context, id oit.Identity) (*firstsend.Receiver, error) {
	r := h.Receiver
	if r.Platform == nil || h.CheckEntry == nil || r.CheckSource == nil || len(r.MessageKey) != ed25519.PublicKeySize ||
		r.Inbox.DB == nil || r.Inbox.DB == r.Platform || r.Inbox.Command == nil {
		return nil, unavailable
	}
	scope, state, err := freehandhost.LocalStatus(ctx, r.Platform, id)
	if err != nil {
		return nil, err
	}
	if err = h.CheckEntry(ctx, scope); err != nil {
		return nil, err
	}
	if !state.Running {
		return nil, nil
	}
	if !state.AdapterReady {
		return nil, unavailable
	}
	db, err := r.Inbox.DB.Acquire(ctx)
	if err != nil {
		return nil, unavailable
	}
	defer db.Release()
	if !inboxReady(ctx, db) {
		return nil, unavailable
	}

	command := r.Inbox.Command
	r.Inbox.Command = func(ctx context.Context, agent string) *exec.Cmd {
		return command(state.Bind(ctx), agent)
	}
	check := r.CheckSource
	r.CheckSource = func(ctx context.Context, current freehand.Scope, purpose, mid, cid string) error {
		if current != scope {
			return governance.Forbidden
		}
		if err := h.CheckEntry(ctx, current); err != nil {
			return err
		}
		if err := check(ctx, current, purpose, mid, cid); err != nil {
			return err
		}
		if purpose == "deliver" {
			// The private claim happens later. Command repeats the boot check
			// under the schedule lock after that claim has committed.
			observed, hot, err := freehandhost.LocalStatus(state.Bind(ctx), r.Platform, id)
			if err != nil || observed != scope || !hot.AdapterReady {
				return unavailable
			}
		}
		return nil
	}
	return &r, nil
}

// Even with personal memory off, a fresh claim reads the pinned version.
// Check the upgraded private store without reading messages or reserving work.
func inboxReady(ctx context.Context, db *pgxpool.Conn) bool {
	if _, err := db.Exec(ctx, `SELECT ledger,operator_id,message_id,agent,conversation,fingerprint,
 ab_number,ab_selection,payable_filters,turn,native_session,reply,memory_version,preferences
 FROM freehand_messages LIMIT 0`); err != nil {
		return false
	}
	var ready bool
	err := db.QueryRow(ctx, `SELECT current_setting('transaction_read_only')='off'
 AND has_table_privilege('freehand_messages','INSERT')
 AND has_table_privilege('freehand_messages','UPDATE')
 AND EXISTS (SELECT FROM pg_attribute a JOIN pg_attrdef d ON d.adrelid=a.attrelid AND d.adnum=a.attnum
   WHERE a.attrelid='freehand_messages'::regclass AND a.attname='memory_version'
   AND a.atttypid='bigint'::regtype AND a.attnotnull AND pg_get_expr(d.adbin,d.adrelid)='0')
 AND EXISTS (SELECT FROM pg_attribute WHERE attrelid='freehand_messages'::regclass
   AND attname='preferences' AND atttypid='jsonb'::regtype AND NOT attnotnull AND NOT atthasdef)
 AND EXISTS (SELECT FROM pg_index WHERE indrelid='freehand_messages'::regclass
   AND indisprimary AND indisvalid)
 AND EXISTS (SELECT FROM pg_index WHERE indrelid='freehand_messages'::regclass
   AND indexrelid='freehand_pending'::regclass AND indisunique AND indisvalid)
 AND EXISTS (SELECT FROM pg_index WHERE indrelid='freehand_messages'::regclass
   AND indexrelid='freehand_revisions'::regclass AND indisunique AND indisvalid
   AND ARRAY(SELECT pg_get_indexdef(indexrelid,k,false) FROM generate_series(1,indnkeyatts) k)
       = ARRAY['ledger','operator_id','agent','memory_version']
   AND pg_get_expr(indpred,indrelid,true)='preferences IS NOT NULL')`).Scan(&ready)
	return err == nil && ready
}
