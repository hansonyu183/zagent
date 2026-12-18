package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Only the trusted host sees execution IDs. The payload never includes a
// credential or result. The two keys are domain separated from grant sealing.
type executions struct {
	seal   cipher.AEAD
	digest [32]byte
}

func newExecutions(ctx context.Context, db *pgxpool.Pool, key []byte) (*executions, error) {
	derive := func(label string) []byte {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte("oit/ab/v1/" + label))
		return mac.Sum(nil)
	}
	block, err := aes.NewCipher(derive("request"))
	if err != nil {
		return nil, err
	}
	seal, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	_, err = db.Exec(ctx, `CREATE TABLE IF NOT EXISTS oit_ab_requests (
 request_key text PRIMARY KEY, agent text NOT NULL, sealed bytea NOT NULL);
ALTER TABLE oit_ab_requests ADD COLUMN IF NOT EXISTS confirmation_id uuid`)
	if err != nil {
		return nil, err
	}
	return &executions{seal, [32]byte(derive("evidence"))}, nil
}

type abTarget struct{ Ledger, Operator, Number string }

// Persist before Wait. A crash on either side of its commit can only be
// reconciled using this key, never by matching parameters.
func (h *host) begin(ctx context.Context, ledger, number string) (abRequest, error) {
	t := abTarget{Ledger: ledger, Number: number}
	var key string
	err := h.db.QueryRow(ctx, `SELECT gen_random_uuid()::text,operator FROM oit_bindings JOIN oit_agents USING(agent)
 WHERE agent=$1 AND ledger=$2 AND kind='user' AND state='active'`, h.agent, ledger).Scan(&key, &t.Operator)
	if err != nil {
		return abRequest{}, err
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return abRequest{}, err
	}
	nonce := make([]byte, h.requests.seal.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return abRequest{}, err
	}
	sealed := h.requests.seal.Seal(nonce, nonce, raw, []byte(h.agent+"\x00"+key))
	_, err = h.db.Exec(ctx, "INSERT INTO oit_ab_requests(request_key,agent,sealed) VALUES($1,$2,$3)", key, h.agent, sealed)
	if err != nil {
		return abRequest{}, err
	}
	return h.request(key, t), nil
}

func (h *host) request(key string, t abTarget) abRequest {
	return abRequest{
		key: key, binding: oit.Binding{Agent: h.agent, Identity: oit.Identity{Ledger: t.Ledger, Operator: t.Operator}},
		number: t.Number, digestKey: h.requests.digest,
	}
}

func (h *host) restore(ctx context.Context, key string) (abRequest, error) {
	return h.restoreRequest(ctx, key, false)
}

// Only a fresh host copy in the management listener resolves the original agent.
func (h *host) restoreRequest(ctx context.Context, key string, resolveAgent bool) (abRequest, error) {
	var agent string
	var sealed []byte
	var id *string
	err := h.db.QueryRow(ctx, "SELECT agent,sealed,confirmation_id::text FROM oit_ab_requests WHERE request_key=$1", key).Scan(&agent, &sealed, &id)
	n := h.requests.seal.NonceSize()
	if err != nil || len(sealed) < n || (!resolveAgent && agent != h.agent) {
		return abRequest{}, oit.ErrUnavailable
	}
	h.agent = agent
	raw, err := h.requests.seal.Open(nil, sealed[:n], sealed[n:], []byte(h.agent+"\x00"+key))
	var t abTarget
	if err != nil || json.Unmarshal(raw, &t) != nil || h.sync(ctx) != nil || !h.validNumber(t.Number) || h.policy(ctx) != "confirm" {
		return abRequest{}, oit.ErrUnavailable
	}
	r := h.request(key, t)
	r.confirmationID = id
	return r, nil
}

func (h *host) resume(ctx context.Context, key string) reply {
	r, err := h.restore(ctx, key)
	// A resumed operation can never enter the ordinary allow path.
	if err != nil || h.confirm(ctx, r, managementReconcile, nil) != nil {
		return reply{State: "unavailable"}
	}
	return reply{State: "confirm"}
}
