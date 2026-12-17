//go:build oit_wait

package main

import (
	"context"

	"github.com/hansonyu183/zagent/internal/management"
	"github.com/hansonyu183/zagent/internal/oit"
)

func init() {
	managementWait = func(h *host, ctx context.Context, key string, b oit.Binding, operation string, current abCurrent) error {
		store := management.Confirmations{DB: h.db, Current: func(ctx context.Context, request string) (management.OperationEvidence, error) {
			target, projection, err := current(ctx, request)
			if err != nil {
				return management.OperationEvidence{}, err
			}
			return management.OperationEvidence{Binding: b, Operation: operation, Target: target, Parameters: target, Baseline: projection}, nil
		}}
		_, err := store.Wait(ctx, key)
		return err
	}
}
