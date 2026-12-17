package management_test

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/oit"
	oittest "github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Drive B2 from the trusted side with real session proofs supplied by the isolated test.
func TestConnect(t *testing.T) {
	if os.Getenv("ZA41_WORKER") == "" {
		t.Skip("run tests/management/run.sh")
	}
	service := bindingService(t)
	ctx := context.Background()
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

func bindingService(t *testing.T) *oit.Service {
	ctx := context.Background()

	db, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	service, err := oit.New(ctx, db, "http://127.0.0.1:18737", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func TestDeskBindings(t *testing.T) {
	if os.Getenv("ZA55_DESK") != "1" {
		t.Skip("run tests.scheduler.desk")
	}
	service := bindingService(t)
	for i := 0; i < 10; i++ {
		slot := fmt.Sprintf("load%d", i)
		client := oittest.LoginAs(t, "trial", slot)
		b := oit.Binding{Agent: slot, Identity: oit.Identity{Ledger: "trial", Operator: slot}}
		if err := service.Connect(context.Background(), b, client.Token); err != nil {
			t.Fatal(err)
		}
	}
}
