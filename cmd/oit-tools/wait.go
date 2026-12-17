package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"strings"

	"github.com/hansonyu183/zagent/internal/oit"
)

// One trusted execution, supplied outside the tool payload. A retry must
// restore the same opaque key, original target and private digest key.
type abRequest struct {
	key            string
	confirmationID *string
	binding        oit.Binding
	number         string
	digestKey      [32]byte
}

// Only the target (also the sole parameter) and read projection digests
// cross the boundary. Neither digest identifies an execution.
type abCurrent func(context.Context, string) (target, projection [32]byte, err error)

func (h *host) confirm(ctx context.Context, r abRequest, check abCheck, result *[]oit.Receipt) error {
	b := r.binding
	if strings.TrimSpace(r.key) == "" || check == nil || r.digestKey == [32]byte{} ||
		b.Agent != h.agent || b.Ledger == "" || b.Operator == "" {
		return oit.ErrDenied
	}
	digest := func(field, value string) [32]byte {
		mac := hmac.New(sha256.New, r.digestKey[:])
		mac.Write([]byte(field + "\x00" + value))
		return [32]byte(mac.Sum(nil))
	}
	return check(h, ctx, r.key, b, h.operation(), func(ctx context.Context, key string) (target, projection [32]byte, err error) {
		if key != r.key {
			return target, projection, oit.ErrDenied
		}
		owner, err := h.service.Lookup(ctx, b.Identity)
		if err != nil {
			return target, projection, err
		}
		if !owner.Bound || owner.Agent != b.Agent || owner.Kind != oit.User {
			return target, projection, oit.ErrDenied
		}
		rows, err := h.service.Receipts(ctx, oit.Request{Agent: b.Agent, Ledgers: []string{b.Ledger}}, r.number)
		if err != nil {
			return target, projection, err
		}
		if rows[0].Source != b.Identity {
			return target, projection, oit.ErrDenied
		}
		// Only a single Consume call supplies private storage for its own read.
		if result != nil {
			*result = rows
		}
		return digest("number", r.number), digest("amount", rows[0].NativeAmount), nil
	})
}

// The management adapter is linked only in builds containing #67.
var managementWait, managementReconcile abCheck

type abCheck func(*host, context.Context, string, oit.Binding, string, abCurrent) error
