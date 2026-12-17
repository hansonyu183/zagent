// Compiled only in the disposable #69 + #109 integration tree.
package dispatch

import (
	"context"

	"github.com/hansonyu183/zagent/internal/oit"
)

type Check struct {
	Number  string
	Allowed bool
}

func (h *Host) TrackReference() *[]Check {
	var checks []Check
	h.local.Receiver.CheckABReference = func(ctx context.Context, b oit.Binding, ledger, number string) error {
		if ledger != "trial" {
			panic("unexpected reference")
		}
		err := oit.CheckABReference(ctx, b, ledger, number)
		checks = append(checks, Check{number, err == nil})
		return err
	}
	return &checks
}
