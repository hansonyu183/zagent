// Package oit owns OIT identities inside the trusted, independent tool service.
// Agent IDs and reservations come from the platform, never from a tool payload.
package oit

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"errors"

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
// leaves the sealed credential inaccessible to reads and available for retry.
func (s *Service) Stop(ctx context.Context, b Binding, reason StopReason) error {
	switch reason {
	case Revoked, Disabled, Unbound:
	default:
		return ErrDenied
	}
	var sealed []byte
	err := s.db.QueryRow(ctx, `UPDATE oit_bindings SET state=$4
 WHERE agent=$1 AND ledger=$2 AND operator=$3 RETURNING sealed`, b.Agent, b.Ledger, b.Operator, reason).Scan(&sealed)
	if err != nil || sealed == nil {
		return err
	}
	grant, err := s.open(b, sealed)
	if err != nil {
		return err
	}
	if s.grants.Revoke(ctx, b, grant) != nil {
		return ErrOffline
	}
	_, err = s.db.Exec(ctx, `UPDATE oit_bindings SET sealed=NULL WHERE agent=$1 AND ledger=$2 AND operator=$3 AND sealed=$4`, b.Agent, b.Ledger, b.Operator, sealed)
	return err
}
