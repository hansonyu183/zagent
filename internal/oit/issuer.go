package oit

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// NewToolService is for the independent trusted service only. Keep the
// local AES key independent of the caller secret shared with oit-go.
func NewToolService(ctx context.Context, db *pgxpool.Pool, endpoint string, key []byte, callerKey string) (*Service, error) {
	secret, err := hex.DecodeString(callerKey)
	if err != nil || len(secret) < 32 || bytes.Equal(secret, key) {
		return nil, ErrOffline
	}
	return New(ctx, db, endpoint, key, &issuer{endpoint, callerKey})
}

type issuer struct{ endpoint, callerKey string }

func (i *issuer) post(ctx context.Context, b Binding, action, credential, token, csrf, scope string, out any) error {
	data, err := json.Marshal(struct {
		Client     string `json:"client"`
		Operator   string `json:"operator"`
		Credential string `json:"credential,omitempty"`
		Scope      string `json:"scope,omitempty"`
	}{b.Agent, b.Operator, credential, scope})
	if err != nil {
		return ErrOffline
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, i.endpoint+"/api/v1/_delegation/"+action, bytes.NewReader(data))
	if err != nil {
		return ErrOffline
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-OIT-Delegation-Key", i.callerKey)
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	return send(req, b.Ledger, token, out)
}

func (i *issuer) Issue(ctx context.Context, b Binding, token, csrf string) ([]byte, error) {
	var response struct{ Credential string }
	if err := i.post(ctx, b, "issue", "", token, csrf, "", &response); err != nil {
		return nil, err
	}
	return []byte(response.Credential), nil
}

func (i *issuer) Exchange(ctx context.Context, b Binding, credential []byte) (Access, error) {
	var response struct {
		Scope, Token string
		ExpiresAt    time.Time
		Permissions  struct{ CanReadAB *bool }
	}
	if err := i.post(ctx, b, "exchange", string(credential), "", "", "", &response); err != nil {
		return Access{}, err
	}
	if response.Scope != "identity-ab-v1" || response.Token == "" || !response.ExpiresAt.After(time.Now()) || response.Permissions.CanReadAB == nil {
		return Access{}, ErrOffline
	}
	return Access{Token: response.Token, CanReadAB: *response.Permissions.CanReadAB}, nil
}

func (i *issuer) Revoke(ctx context.Context, b Binding) error {
	var response struct{ State string }
	if err := i.post(ctx, b, "revoke", "", "", "", "", &response); err != nil {
		return err
	}
	if response.State != "revoked" {
		return ErrOffline
	}
	return nil
}

func (i *issuer) Status(ctx context.Context, b Binding) (string, error) {
	var response struct{ State string }
	if err := i.post(ctx, b, "status", "", "", "", "", &response); err != nil {
		return "", err
	}
	switch response.State {
	case "absent", "active", "revoked":
		return response.State, nil
	default:
		return "", ErrOffline
	}
}
