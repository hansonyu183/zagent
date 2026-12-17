//go:build oit_wait

package main

import (
	"context"
	"encoding/json"

	"github.com/hansonyu183/zagent/internal/management"
	"github.com/hansonyu183/zagent/internal/oit"
)

func init() {
	managementWait = func(h *host, ctx context.Context, key string, b oit.Binding, operation string, current abCurrent) error {
		receipt, err := h.confirmations(b, operation, current).Wait(ctx, key)
		if err != nil {
			return err
		}
		// Only an acknowledged initial Wait can supply the delivery ID.
		return h.db.QueryRow(ctx, `UPDATE oit_ab_requests SET confirmation_id=$3
 WHERE request_key=$1 AND agent=$2 AND confirmation_id IS NULL RETURNING 1`, key, h.agent, receipt.ID).Scan(nil)
	}
	managementReconcile = func(h *host, ctx context.Context, key string, b oit.Binding, operation string, current abCurrent) error {
		_, err := h.confirmations(b, operation, current).Reconcile(ctx, key)
		return err
	}
	managementDeliver = (*host).deliver
}

func (h *host) confirmations(b oit.Binding, operation string, current abCurrent) management.Confirmations {
	return management.Confirmations{DB: h.db, Current: func(ctx context.Context, request string) (management.OperationEvidence, error) {
		target, projection, err := current(ctx, request)
		if err != nil {
			return management.OperationEvidence{}, err
		}
		return management.OperationEvidence{Binding: b, Operation: operation, Target: target, Parameters: target, Baseline: projection}, nil
	}}
}

// deliver is private to the trusted host. Neither a tool call nor reconciliation
// supplies an approval ID or the manager's lifecycle signal.
func (h *host) deliver(ctx context.Context, key string, out *json.Encoder) error {
	unavailable := reply{State: "unavailable"}
	r, err := h.restore(ctx, key)
	if err != nil || r.confirmationID == nil {
		return out.Encode(unavailable)
	}
	// Pin all Consume checks and the final release to the same manager.
	watch, err := management.WatchManager(ctx)
	if err != nil {
		return out.Encode(unavailable)
	}
	defer watch.Close()
	consume := func(h *host, ctx context.Context, key string, b oit.Binding, operation string, current abCurrent) error {
		store := h.confirmations(b, operation, current)
		store.Ready = watch.Ready
		return store.Consume(ctx, *r.confirmationID, key)
	}
	var rows []oit.Receipt
	if h.confirm(ctx, r, consume, &rows) != nil || watch.Ready() != nil {
		// A commit may have succeeded. Never retry or recover the data by reading again.
		return out.Encode(unavailable)
	}
	return out.Encode(reply{State: "ok", Rows: rows})
}
