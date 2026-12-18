package management

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/principal"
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

// OperationEvidence comes from the trusted source, never employee or model input.
// Target, parameters and source revision are digests, not business payloads.
type OperationEvidence struct {
	Binding                      principal.Binding
	Operation                    string
	Target, Parameters, Baseline [32]byte
}

// Confirmations is for the trusted host only. Use a per-call Current closure
// to keep source data private until Consume returns nil.
type Confirmations struct {
	DB *pgxpool.Pool
	// Ready checks trusted management availability, independent of DB liveness.
	// Without it the host can register waiting requests but cannot consume.
	Ready func() error
	// Resolve the original operation by its stable, unique execution key.
	// The source must check current permissions and return a fresh revision.
	Current func(ctx context.Context, request string) (OperationEvidence, error)
}

// Confirmation is a receipt. No state authorizes disclosure.
type Confirmation struct{ ID, State string }

func confirmedOperation(name string) bool {
	parts := strings.SplitN(name, ":", 3)
	return len(parts) == 3 && parts[0] == "operation" && parts[1] != "" && parts[2] != "" && strings.TrimSpace(name) == name
}

// Recheck the active personal binding and #41 policy in the writing transaction.
func (s Confirmations) scope(ctx context.Context, tx pgx.Tx, request string) (principal.Identity, []byte, error) {
	var empty principal.Identity
	if s.Current == nil || strings.TrimSpace(request) == "" {
		return empty, nil, governance.Forbidden
	}
	op, err := s.Current(ctx, request)
	if err != nil {
		return empty, nil, err
	}
	b := op.Binding
	if !confirmedOperation(op.Operation) || op.Target == [32]byte{} || op.Parameters == [32]byte{} || op.Baseline == [32]byte{} {
		return empty, nil, governance.Forbidden
	}
	err = tx.QueryRow(ctx, `SELECT 1 FROM gov_agents WHERE id=$1 AND enabled AND owner_id IS NULL AND channel=$2 AND subject=$3 FOR SHARE`, b.Agent, b.Channel, b.Subject).Scan(nil)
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

// Wait registers or reads the same request with fresh matching evidence.
func (s Confirmations) Wait(ctx context.Context, request string) (Confirmation, error) {
	return s.receipt(ctx, request, true)
}

func (s Confirmations) receipt(ctx context.Context, request string, register bool) (Confirmation, error) {
	var result Confirmation
	if s.DB == nil {
		return result, governance.Forbidden
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		_, digest, err := s.scope(ctx, tx, request)
		if err != nil {
			return err
		}
		if register {
			_, err = tx.Exec(ctx, `INSERT INTO management_confirmations(request_key,digest) VALUES($1,$2) ON CONFLICT(request_key) DO NOTHING`, request, digest)
			if err != nil {
				return err
			}
		}
		err = tx.QueryRow(ctx, `SELECT id::text,state FROM management_confirmations WHERE request_key=$1 AND digest=$2`, request, digest).Scan(&result.ID, &result.State)
		if errors.Is(err, pgx.ErrNoRows) {
			return governance.Conflict
		}
		return err
	})
	if err != nil {
		return Confirmation{}, err
	}
	return result, nil
}

func (s Confirmations) decide(ctx context.Context, id, proof string) error {
	decision, err := verifyChoice(os.Getenv("ZAGENT_CONFIRM_PUBLIC_KEY"), id, proof, time.Now().Unix())
	if err != nil || s.DB == nil {
		return governance.Forbidden
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var request string
		var saved []byte
		err := tx.QueryRow(ctx, `SELECT request_key,digest FROM management_confirmations WHERE id=$1 AND state='waiting' FOR UPDATE`, id).Scan(&request, &saved)
		if errors.Is(err, pgx.ErrNoRows) {
			return governance.Conflict
		}
		if err != nil {
			return err
		}
		handler, digest, err := s.scope(ctx, tx, request)
		if err != nil {
			return err
		}
		// Waiting for the row lock and rechecking the source can outlast the proof.
		if decision.Channel != handler.Channel || decision.Subject != handler.Subject || !bytes.Equal(digest, saved) {
			return governance.Forbidden
		}
		if _, err = logOperation(ctx, tx, session{subject: handler.Subject, channel: handler.Channel}, "confirmation/"+decision.Choice, 200, id); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE management_confirmations SET state=$2,decided_at=clock_timestamp()
 WHERE id=$1 AND clock_timestamp()<to_timestamp($3)`, id, decision.Choice, decision.Expires)
		if err == nil && tag.RowsAffected() != 1 {
			return governance.Forbidden
		}
		return err
	})
}

// Consume requires a live manager and an acknowledged commit. On any error,
// discard the result, even if the record was consumed. Reconcile by original key.
func (s Confirmations) Consume(ctx context.Context, id, request string) error {
	if s.DB == nil || s.Ready == nil {
		return governance.Forbidden
	}
	if err := s.Ready(); err != nil {
		return err
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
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
		// The manager may have stopped while waiting for locks or the source.
		if err = s.Ready(); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE management_confirmations SET state='consumed',consumed_at=clock_timestamp() WHERE id=$1`, id)
		return err
	})
	if err != nil {
		return err
	}
	return s.Ready()
}
