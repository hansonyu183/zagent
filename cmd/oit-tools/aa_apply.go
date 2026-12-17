//go:build oit_wait

package main

import (
	"context"
	"crypto/rand"
	"encoding/json"

	"github.com/hansonyu183/zagent/internal/management"
	"github.com/hansonyu183/zagent/internal/oit"
)

func (h host) canReadPosting(ctx context.Context) bool {
	return h.onlinePolicy(ctx, "sup.v_ab.by-number") == "allow" && h.onlinePolicy(ctx, "sup.v_ab.posting") == "allow"
}

// apply accepts just the trusted host's key. No command can supply the approval
// ID, replace the original request, or turn a read-back into a submission.
func (s *currentHost) apply(ctx context.Context, key string) reply {
	pending := reply{State: "unresolved"}
	value, ok := s.live.Load(key)
	if !ok {
		return pending
	}
	a := value.(*liveAA)
	h := s.host
	original := a.original
	h.agent = original.Agent
	p := h.browserSession(original.Login)
	q := original.Check
	watch, err := management.WatchManager(ctx)
	if err != nil {
		return pending
	}
	defer watch.Close()
	var before oit.AAPosting
	store := management.Confirmations{DB: h.db, Ready: watch.Ready, Current: func(ctx context.Context, k string) (management.OperationEvidence, error) {
		op, err := s.current(ctx, k)
		if err != nil || !h.canReadPosting(ctx) {
			return op, oit.ErrDenied
		}
		if q.Action != "create-from-aa" {
			post, e := h.service.AAPosting(ctx, p, q.ID)
			if e != nil || post.Revision != q.Baseline {
				return op, oit.ErrDenied
			}
			before = post
		}
		return op, nil
	}}
	if store.Consume(ctx, a.id, key) != nil {
		return pending
	}
	s.forget(key)
	// Write the verification material before the only send. Losing either
	// commit acknowledgement must never create another submission opportunity.
	if h.saveResult(ctx, key, original, before) != nil || watch.Ready() != nil {
		return pending
	}
	err = h.service.SubmitAA(ctx, p, q)
	if err == oit.ErrDenied || watch.Ready() != nil {
		return pending
	}
	// A dropped response is indistinguishable from success until independently
	// checked. Never use its body to populate the result.
	return h.readResult(ctx, original, before, watch)
}

func (h host) readResult(ctx context.Context, a aaOriginal, before oit.AAPosting, watch *management.ManagerWatch) reply {
	q := a.Check
	q.Phase = "result"
	if q.Action == "edit" {
		q.Before = before.Receipt
	}
	result := h.verifyAA(ctx, a.Ledger, a.Operator, a.Login, q, nil)
	p := h.browserSession(a.Login)
	if result.State != "snapshot-matched" || !h.canReadPosting(ctx) || !h.service.MatchAAPosting(ctx, p, q) || h.service.CheckBrowser(ctx, p, true) != nil || !h.canReadPosting(ctx) || watch.Ready() != nil {
		return reply{State: "unresolved"}
	}
	return result
}

// AEAD associated data binds the private row to the original session and
// parameters without storing credentials, login catalogs or request bodies.
func resultContext(key string, a aaOriginal) ([]byte, error) {
	return json.Marshal([]any{"aa-result-v1", key, a.Agent, a.Ledger, a.Operator, a.Login.Data.Token, a.Check})
}

func (h host) saveResult(ctx context.Context, key string, a aaOriginal, before oit.AAPosting) error {
	aad, err := resultContext(key, a)
	if err != nil {
		return err
	}
	box := h.requests.seal
	nonce := make([]byte, box.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	raw, err := json.Marshal(before)
	if err != nil {
		return err
	}
	sealed := box.Seal(nonce, nonce, raw, aad)
	_, err = h.db.Exec(ctx, "INSERT INTO oit_aa_results VALUES($1,$2)", key, sealed)
	return err
}

func (h host) verifyResult(ctx context.Context, key string, a aaOriginal) reply {
	pending := reply{State: "unresolved"}
	h.agent = a.Agent
	var sealed []byte
	box := h.requests.seal
	n := box.NonceSize()
	aad, err := resultContext(key, a)
	if err != nil || h.db.QueryRow(ctx, "SELECT sealed FROM oit_aa_results WHERE request_key=$1", key).Scan(&sealed) != nil || len(sealed) < n {
		return pending
	}
	var before oit.AAPosting
	raw, err := box.Open(nil, sealed[:n], sealed[n:], aad)
	if err != nil || json.Unmarshal(raw, &before) != nil || before.Revision != a.Check.Baseline {
		return pending
	}
	watch, err := management.WatchManager(ctx)
	if err != nil {
		return pending
	}
	defer watch.Close()
	return h.readResult(ctx, a, before, watch)
}
