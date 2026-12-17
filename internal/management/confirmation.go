package management

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const confirmationSchema = `;
CREATE TABLE IF NOT EXISTS management_confirmations (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 request_key text NOT NULL UNIQUE,
 digest bytea NOT NULL,
 state text NOT NULL DEFAULT 'waiting' CHECK(state IN ('waiting','approved','rejected','consumed')),
 created_at timestamptz NOT NULL DEFAULT now(), decided_at timestamptz, consumed_at timestamptz
)`

// Trusted operation evidence only, never decoded from employee or model input.
// Target, parameters and source revision are digests, not business payloads.
type operationEvidence struct {
	Binding                      oit.Binding
	Operation                    string
	Target, Parameters, Baseline [32]byte
}

type confirmations struct {
	db *pgxpool.Pool
	// Resolve the original operation by its stable, unique execution key.
	// The source must check current permissions and return a fresh revision.
	current func(ctx context.Context, request string) (operationEvidence, error)
	// Verify current employee eligibility, audience, intent and proof for this ID.
	verify func(ctx context.Context, id, proof string) (oit.Identity, string, error)
}

type confirmation struct{ ID, State string }

// Recheck the active personal binding and #41 policy in the writing transaction.
func (s confirmations) scope(ctx context.Context, tx pgx.Tx, request string) (oit.Identity, []byte, error) {
	var empty oit.Identity
	if s.current == nil || strings.TrimSpace(request) == "" {
		return empty, nil, governance.Forbidden
	}
	op, err := s.current(ctx, request)
	if err != nil {
		return empty, nil, err
	}
	b := op.Binding
	if !strings.HasPrefix(op.Operation, "operation:") || op.Target == [32]byte{} || op.Parameters == [32]byte{} || op.Baseline == [32]byte{} {
		return empty, nil, governance.Forbidden
	}
	err = tx.QueryRow(ctx, `SELECT 1 FROM gov_agents a JOIN oit_bindings b ON b.agent=a.id JOIN oit_agents o ON o.agent=a.id
 WHERE a.id=$1 AND a.enabled AND a.owner_id IS NULL AND o.kind='user'
 AND b.ledger=$2 AND b.operator=$3 AND b.state='active' FOR SHARE`, b.Agent, b.Ledger, b.Operator).Scan(nil)
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, nil, governance.Forbidden
	}
	if err != nil {
		return empty, nil, err
	}
	// Include absent assignments: a new overriding template must not race consumption.
	if _, err = tx.Exec(ctx, "LOCK TABLE gov_assignments,gov_templates IN SHARE MODE"); err != nil {
		return empty, nil, err
	}
	policy, err := governance.CheckPolicy(ctx, tx, governance.Check{Agent: b.Agent, Resource: op.Operation})
	if err != nil {
		return empty, nil, err
	}
	if policy.(map[string]string)["decision"] != "confirm" {
		return empty, nil, governance.Forbidden
	}
	raw, err := json.Marshal(op)
	if err != nil {
		return empty, nil, err
	}
	digest := sha256.Sum256(raw)
	return b.Identity, digest[:], nil
}

func (s confirmations) wait(ctx context.Context, request string) (confirmation, error) {
	var result confirmation
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		_, digest, err := s.scope(ctx, tx, request)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO management_confirmations(request_key,digest) VALUES($1,$2) ON CONFLICT(request_key) DO NOTHING`, request, digest)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT id::text,state FROM management_confirmations WHERE request_key=$1 AND digest=$2`, request, digest).Scan(&result.ID, &result.State)
		if errors.Is(err, pgx.ErrNoRows) {
			return governance.Conflict
		}
		return err
	})
	if err != nil {
		return confirmation{}, err
	}
	return result, nil
}

func (s confirmations) decide(ctx context.Context, id, proof string) error {
	if s.verify == nil || proof == "" {
		return governance.Forbidden
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var request string
		var saved []byte
		err := tx.QueryRow(ctx, `SELECT request_key,digest FROM management_confirmations WHERE id=$1 AND state='waiting' FOR UPDATE`, id).Scan(&request, &saved)
		if errors.Is(err, pgx.ErrNoRows) {
			return governance.Conflict
		}
		if err != nil {
			return err
		}
		actor, choice, err := s.verify(ctx, id, proof)
		if err != nil {
			return err
		}
		if choice != "approved" && choice != "rejected" {
			return governance.Forbidden
		}
		handler, digest, err := s.scope(ctx, tx, request)
		if err != nil {
			return err
		}
		if actor != handler || !bytes.Equal(digest, saved) {
			return governance.Forbidden
		}
		_, err = tx.Exec(ctx, `UPDATE management_confirmations SET state=$2,decided_at=clock_timestamp() WHERE id=$1`, id, choice)
		return err
	})
}

// Only a successful commit consumes the local approval. It cannot attest to a
// downstream business effect. A lost reply must be reconciled by the same key.
func (s confirmations) consume(ctx context.Context, id, request string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var saved []byte
		err := tx.QueryRow(ctx, `SELECT digest FROM management_confirmations WHERE id=$1 AND request_key=$2 AND state='approved' FOR UPDATE`, id, request).Scan(&saved)
		if errors.Is(err, pgx.ErrNoRows) {
			return governance.Conflict
		}
		if err != nil {
			return err
		}
		_, digest, err := s.scope(ctx, tx, request)
		if err != nil {
			return err
		}
		if !bytes.Equal(digest, saved) {
			return governance.Conflict
		}
		_, err = tx.Exec(ctx, `UPDATE management_confirmations SET state='consumed',consumed_at=clock_timestamp() WHERE id=$1`, id)
		return err
	})
}
