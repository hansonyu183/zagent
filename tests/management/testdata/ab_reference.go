// Compiled only in the disposable #69 + #109 integration tree.
package dispatch

import (
	"context"

	"github.com/hansonyu183/zagent/internal/oit"
)

type Checks struct{ Allowed, Denied int }

func (h *Host) TrackReference() *Checks {
	var checks Checks
	h.local.Receiver.CheckABReference = func(ctx context.Context, b oit.Binding, ledger, number string) error {
		if number != "AB-1" || ledger != "trial" {
			panic("unexpected reference")
		}
		err := oit.CheckABReference(ctx, b, ledger, number)
		if err != nil {
			checks.Denied++
		} else {
			checks.Allowed++
		}
		return err
	}
	return &checks
}
