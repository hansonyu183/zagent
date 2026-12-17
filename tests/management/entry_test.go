package management_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/oit"
)

// Use the live B2 service without an online proof while zagent is down.
func TestBoundRead(t *testing.T) {
	if os.Getenv("ZA46_AMOUNT") == "" {
		t.Skip("run tests/management/run.sh")
	}
	rows, err := toolService(t).Receipts(context.Background(), oit.Request{Agent: "alice", Current: "trial"}, "AB-1")
	if os.Getenv("ZA46_DENIED") == "1" {
		if !errors.Is(err, oit.ErrDenied) || len(rows) != 0 {
			t.Fatal("expected source denial", err)
		}
		return
	}
	if err != nil || len(rows) != 1 || rows[0].Source != (oit.Identity{Ledger: "trial", Operator: "worker"}) || rows[0].NativeAmount != os.Getenv("ZA46_AMOUNT") {
		t.Fatal("receipt mismatch", err)
	}
}
