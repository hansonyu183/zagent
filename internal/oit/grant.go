package oit

import (
	"context"
	"crypto/rand"
	"encoding/json"
)

// Grants is the independent service’s binding-level issuer contract.
// Issue and Revoke must be idempotent per binding. Exchange must authorize
// this binding and return current permissions, never a cached login snapshot.
type Grants interface {
	Status(context.Context, Binding) (string, error)
	Issue(context.Context, Binding, string, string) ([]byte, error)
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
func (s *Service) Authorize(ctx context.Context, b Binding, token, csrf string) error {
	if s.grants == nil || csrf == "" {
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
	// Reissue even if sealed exists. A rotated issuer key invalidates it.
	locked, err := tx.Exec(ctx, `SELECT 1 FROM oit_bindings
 WHERE agent=$1 AND ledger=$2 AND operator=$3 AND state='active' AND grant_requested FOR UPDATE`, b.Agent, b.Ledger, b.Operator)
	if err != nil {
		return err
	}
	if locked.RowsAffected() != 1 {
		return ErrDenied
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	grant, err := s.grants.Issue(ctx, b, token, csrf)
	if err != nil || len(grant) == 0 {
		return ErrOffline
	}
	sealed := s.aead.Seal(nonce, nonce, grant, bindingData(b))
	if _, err = tx.Exec(ctx, `UPDATE oit_bindings SET sealed=$3 WHERE agent=$1 AND ledger=$2`, b.Agent, b.Ledger, sealed); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// GrantStatus is for trusted reconciliation after an uncertain issue.
// Upstream state alone never authorizes a tool call.
func (s *Service) GrantStatus(ctx context.Context, b Binding) (string, error) {
	if s.grants == nil {
		return "", ErrOffline
	}
	return s.grants.Status(ctx, b)
}
