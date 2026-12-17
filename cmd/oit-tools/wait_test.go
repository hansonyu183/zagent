package main

import (
	"context"
	"errors"
	"testing"

	"github.com/hansonyu183/zagent/internal/oit"
)

func TestWaitRequiresOriginal(t *testing.T) {
	ctx := context.Background()
	h := host{agent: "buyer", release: release{Tool: "sup.v_ab.by-number"}}
	b := oit.Binding{Agent: h.agent, Identity: oit.Identity{Ledger: "east", Operator: "worker"}}
	r := abRequest{key: "execution", binding: b, number: "AB-1", digestKey: [32]byte{1}}
	reject := func(*host, context.Context, string, oit.Binding, string, abCurrent) error {
		t.Fatal("mismatched request reached wait")
		return nil
	}
	for _, change := range []func(*abRequest){
		func(r *abRequest) { r.key = " " },
		func(r *abRequest) { r.binding.Agent = "other" },
		func(r *abRequest) { r.binding.Ledger = "" },
		func(r *abRequest) { r.binding.Operator = "" },
		func(r *abRequest) { r.digestKey = [32]byte{} },
	} {
		bad := r
		change(&bad)
		if h.confirm(ctx, bad, reject, nil) == nil {
			t.Fatal("accepted mismatched request")
		}
	}
	if h.confirm(ctx, r, nil, nil) == nil {
		t.Fatal("accepted unlinked adapter")
	}
	check := func(_ *host, ctx context.Context, key string, got oit.Binding, operation string, current abCurrent) error {
		if key != r.key || got != b || operation != "operation:oit:sup.v_ab.by-number" {
			t.Fatal("wrong operation")
		}
		target, projection, err := current(ctx, "another execution")
		if err == nil || target != [32]byte{} || projection != [32]byte{} {
			t.Fatal("crossed execution boundary")
		}
		return context.Canceled
	}
	if !errors.Is(h.confirm(ctx, r, check, nil), context.Canceled) {
		t.Fatal("lost wait error")
	}
	if got := h.dispatch(ctx, []byte(`{"action":"call","module":"sup","ledger":"east","tool":"sup.v_ab.by-number","number":"AB-1","key":"execution"}`), nil); got.State != "invalid" {
		t.Fatal("accepted client key")
	}
}
