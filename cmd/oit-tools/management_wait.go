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
		store := management.Confirmations{DB: h.db, Current: func(ctx context.Context, request string) (management.OperationEvidence, error) {
			target, projection, err := current(ctx, request)
			if err != nil {
				return management.OperationEvidence{}, err
			}
			return management.OperationEvidence{Binding: b, Operation: operation, Target: target, Parameters: target, Baseline: projection}, nil
		}}
		_, err := method(store, ctx, key)
		return err
	}
}
