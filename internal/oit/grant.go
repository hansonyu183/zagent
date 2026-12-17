package oit

import (
	"context"
	"crypto/rand"
	"encoding/json"
)

// Grants is the required issuer contract, not an assumed HTTP endpoint.
// Issue and Revoke must be idempotent per binding. Exchange must authorize
// this binding and return current permissions, never a cached login snapshot.
type Grants interface {
	Issue(context.Context, Binding, string) ([]byte, error)
	Exchange(context.Context, Binding, []byte) (Access, error)
	Revoke(context.Context, Binding) error
}

type Access struct {
	Token     string `json:"-"`
	CanReadAB bool
}

func bindingData(b Binding) []byte {
	data, _ := json.Marshal(b)
	return data
}

func (s *Service) open(b Binding, sealed []byte) ([]byte, error) {
	if s.aead == nil || len(sealed) < s.aead.NonceSize() {
		return nil, ErrOffline
	}
	n := s.aead.NonceSize()
	grant, err := s.aead.Open(nil, sealed[:n], sealed[n:], bindingData(b))
	if err != nil {
		return nil, ErrOffline
	}
	return grant, nil
}

// Authorize is separate from live binding. Never persist the session token.
func (s *Service) Authorize(ctx context.Context, b Binding, token string) error {
	if s.grants == nil {
		return ErrOffline
	}
	if err := s.verify(ctx, b.Identity, token); err != nil {
		return err
	}
	// Commit intent before issuance. Stop must revoke by binding even when the
	// issuer reply or the subsequent transaction commit is lost.
	_, err := s.db.Exec(ctx, `UPDATE oit_bindings SET grant_requested=true
 WHERE agent=$1 AND ledger=$2 AND operator=$3 AND state='active' AND NOT grant_requested`, b.Agent, b.Ledger, b.Operator)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var exists bool
	err = tx.QueryRow(ctx, `SELECT sealed IS NOT NULL FROM oit_bindings
 WHERE agent=$1 AND ledger=$2 AND operator=$3 AND state='active' AND grant_requested FOR UPDATE`, b.Agent, b.Ledger, b.Operator).Scan(&exists)
	if err != nil {
		return err
	}
	if exists {
		return tx.Commit(ctx)
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	grant, err := s.grants.Issue(ctx, b, token)
	if err != nil || len(grant) == 0 {
		return ErrOffline
	}
	sealed := s.aead.Seal(nonce, nonce, grant, bindingData(b))
	if _, err = tx.Exec(ctx, `UPDATE oit_bindings SET sealed=$3 WHERE agent=$1 AND ledger=$2`, b.Agent, b.Ledger, sealed); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
