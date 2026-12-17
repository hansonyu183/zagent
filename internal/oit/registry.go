// Package oit owns OIT identities inside the trusted, independent tool service.
// Agent IDs and reservations come from the platform, never from a tool payload.
package oit

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Identity struct{ Ledger, Operator string }
type Binding struct {
	Agent string
	Identity
}
type Kind string

const (
	User      Kind = "user"
	Dedicated Kind = "dedicated"
)

type Owner struct {
	Agent string
	Kind  Kind
	Bound bool
}

type StopReason string

const (
	Disabled StopReason = "disabled"
	Revoked  StopReason = "revoked"
	Unbound  StopReason = "unbound"
)

var (
	ErrDenied      = errors.New("OIT identity or operation denied")
	ErrOffline     = errors.New("OIT offline authorization unavailable")
	ErrUnavailable = errors.New("OIT unavailable")
)

type Service struct {
	db       *pgxpool.Pool
	endpoint string
	grants   Grants
	aead     cipher.AEAD
}

const schema = `
CREATE TABLE IF NOT EXISTS oit_agents (
 agent text PRIMARY KEY CHECK(agent<>''),
 kind text NOT NULL CHECK(kind IN ('user','dedicated'))
);
CREATE TABLE IF NOT EXISTS oit_bindings (
 ledger text NOT NULL CHECK(ledger<>''),
 operator text NOT NULL CHECK(operator<>''),
 agent text NOT NULL REFERENCES oit_agents,
 is_primary boolean NOT NULL,
 state text NOT NULL DEFAULT 'reserved' CHECK(state IN ('reserved','active','disabled','revoked','unbound')),
 grant_requested boolean NOT NULL DEFAULT false,
 sealed bytea,
 PRIMARY KEY(ledger,operator),
 UNIQUE(agent,ledger)
);
CREATE UNIQUE INDEX IF NOT EXISTS oit_primary ON oit_bindings(agent) WHERE is_primary;`

// New accepts a trusted oit-go service address. Without an issuer only live sessions work.
func New(ctx context.Context, db *pgxpool.Pool, endpoint string, key []byte, grants Grants) (*Service, error) {
	s := &Service{db: db, endpoint: endpoint, grants: grants}
	if grants != nil {
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		s.aead, err = cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
	}
	_, err := db.Exec(ctx, schema)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Reserve is a privileged provisioning operation. One operator cannot be
// provisioned twice, including during concurrent directory sync.
func (s *Service) Reserve(ctx context.Context, b Binding, kind Kind, primary bool) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "INSERT INTO oit_agents VALUES($1,$2) ON CONFLICT DO NOTHING", b.Agent, kind); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO oit_bindings(agent,ledger,operator,is_primary)
 SELECT agent,$2,$3,$4 FROM oit_agents WHERE agent=$1 AND kind=$5
 ON CONFLICT DO NOTHING`, b.Agent, b.Ledger, b.Operator, primary, kind)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrDenied
	}
	return tx.Commit(ctx)
}

// Lookup includes reservations so directory sync can exclude dedicated accounts.
func (s *Service) Lookup(ctx context.Context, id Identity) (Owner, error) {
	var o Owner
	err := s.db.QueryRow(ctx, `SELECT agent,kind,state='active' FROM oit_bindings JOIN oit_agents USING(agent)
 WHERE ledger=$1 AND operator=$2`, id.Ledger, id.Operator).Scan(&o.Agent, &o.Kind, &o.Bound)
	return o, err
}

func (s *Service) Connect(ctx context.Context, b Binding, token string) error {
	if err := s.verify(ctx, b.Identity, token); err != nil {
		return err
	}
	tag, err := s.db.Exec(ctx, `UPDATE oit_bindings SET state='active'
 WHERE agent=$1 AND ledger=$2 AND operator=$3 AND state IN ('reserved','active')`, b.Agent, b.Ledger, b.Operator)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrDenied
	}
	return nil
}

// Stop commits denial before contacting the issuer. A failed revocation
// leaves a pending request for idempotent revocation by binding.
func (s *Service) Stop(ctx context.Context, b Binding, reason StopReason) error {
	switch reason {
	case Revoked, Disabled, Unbound:
	default:
		return ErrDenied
	}
	pending, err := markStopped(ctx, s.db, b, reason)
	if err != nil || !pending {
		return err
	}
	return s.revoke(ctx, b)
}

func markStopped(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, b Binding, reason StopReason) (bool, error) {
	var pending bool
	err := db.QueryRow(ctx, `UPDATE oit_bindings SET state=$4,sealed=NULL
 WHERE agent=$1 AND ledger=$2 AND operator=$3 RETURNING grant_requested`, b.Agent, b.Ledger, b.Operator, reason).Scan(&pending)
	return pending, err
}

// DisableIn commits local denial with the personnel snapshot. The caller
// must drain disabled grants after commit, including after an interruption.
func DisableIn(ctx context.Context, tx pgx.Tx, b Binding) error {
	_, err := markStopped(ctx, tx, b, Disabled)
	return err
}

func (s *Service) RevokeDisabled(ctx context.Context, ledger string) error {
	rows, err := s.db.Query(ctx, `SELECT agent,operator FROM oit_bindings WHERE ledger=$1 AND state='disabled' AND grant_requested`, ledger)
	if err != nil {
		return err
	}
	pending, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Binding, error) {
		b := Binding{Identity: Identity{Ledger: ledger}}
		err := row.Scan(&b.Agent, &b.Operator)
		return b, err
	})
	if err != nil {
		return err
	}
	var failures error
	for _, b := range pending {
		failures = errors.Join(failures, s.revoke(ctx, b))
	}
	return failures
}

func (s *Service) revoke(ctx context.Context, b Binding) error {
	if s.grants == nil || s.grants.Revoke(ctx, b) != nil {
		return ErrOffline
	}
	_, err := s.db.Exec(ctx, `UPDATE oit_bindings SET grant_requested=false
 WHERE agent=$1 AND ledger=$2 AND operator=$3`, b.Agent, b.Ledger, b.Operator)
	return err
}
