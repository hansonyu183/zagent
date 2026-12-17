package management_test

import (
	"context"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Drive B2 from the trusted side with real session proofs supplied by the isolated test.
func TestConnect(t *testing.T) {
	if os.Getenv("ZA41_WORKER") == "" {
		t.Skip("run tests/management/run.sh")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	service, err := oit.New(ctx, db, "http://127.0.0.1:18737", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	user := oit.Binding{Agent: "alice", Identity: oit.Identity{Ledger: "trial", Operator: "worker"}}
	bot := oit.Binding{Agent: "bot", Identity: oit.Identity{Ledger: "trial", Operator: "manager"}}
	if service.Connect(ctx, bot, os.Getenv("ZA41_WORKER")) == nil {
		t.Fatal("accepted owner's session")
	}
	for b, token := range map[oit.Binding]string{user: os.Getenv("ZA41_WORKER"), bot: os.Getenv("ZA41_MANAGER")} {
		if err := service.Connect(ctx, b, token); err != nil {
			t.Fatal(err)
		}
	}
}
