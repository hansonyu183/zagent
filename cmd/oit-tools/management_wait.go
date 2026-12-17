//go:build oit_wait

package main

import (
	"context"

	"github.com/hansonyu183/zagent/internal/management"
	"github.com/hansonyu183/zagent/internal/oit"
)

func init() {
	managementWait = adapt(management.Confirmations.Wait)
	managementReconcile = adapt(management.Confirmations.Reconcile)
}

func adapt(method func(management.Confirmations, context.Context, string) (management.Confirmation, error)) abCheck {
	return func(h *host, ctx context.Context, key string, b oit.Binding, operation string, current abCurrent) error {
		_, err := method(h.confirmations(b, operation, current), ctx, key)
		return err
	}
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
func (h *host) deliver(ctx context.Context, key, id string) reply {
	unavailable := reply{State: "unavailable"}
	if id == "" {
		return unavailable
	}
	r, err := h.restore(ctx, key)
	if err != nil {
		return unavailable
	}
	// Pin all Consume checks and the final release to the same manager.
	watch, err := management.WatchManager(ctx)
	if err != nil {
		return unavailable
	}
	defer watch.Close()
	consume := func(h *host, ctx context.Context, key string, b oit.Binding, operation string, current abCurrent) error {
		store := h.confirmations(b, operation, current)
		store.Ready = watch.Ready
		return store.Consume(ctx, id, key)
	}
	var rows []oit.Receipt
	if h.confirm(ctx, r, consume, &rows) != nil || watch.Ready() != nil {
		// A commit may have succeeded. Never retry or recover the data by reading again.
		return unavailable
	}
	return reply{State: "ok", Rows: rows}
}
