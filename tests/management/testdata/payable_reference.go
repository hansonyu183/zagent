package dispatch

import (
	"context"

	"github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/internal/oit"
)

func (h *Host) TrackPayables() *[]bool {
	var checks []bool
	h.local.Receiver.Inbox.CheckPayables = firstsend.PayableCheck(func(ctx context.Context, b oit.Binding) error {
		err := oit.CheckPayables(ctx, b)
		checks = append(checks, err == nil)
		return err
	})
	return &checks
}
