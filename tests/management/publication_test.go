package management_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

func freehandInstaller() sandbox.FreehandInstaller {
	return sandbox.FreehandInstaller{Socket: os.Getenv("ZAGENT_SOCKET"), Image: os.Getenv("ZAGENT_IMAGE"), Gateway: "https://gateway.test/v1", FrameworkVersion: "0.1.5", Adapter: governance.FreehandAdapter}
}

// The isolated harness exclusively owns these new, channel-free sandboxes.
// No message runner is started before or during the publication transaction.
func TestIsolatedLoad(t *testing.T) {
	if os.Getenv("ZA40_LOAD") != "1" {
		t.Skip("requires tests/management/run.sh and an isolated installation image")
	}
	ctx := context.Background()
	db, err := pgx.Connect(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	installer := freehandInstaller()
	for _, agent := range []string{"alice", "bot"} {
		container, code := sandbox.OwnedID(ctx, installer.Socket, agent)
		if code != 200 {
			t.Fatal(code)
		}
		var version int64
		if err = db.QueryRow(ctx, "SELECT version FROM gov_frameworks WHERE agent=$1", agent).Scan(&version); err != nil {
			t.Fatal(err)
		}
		install := func(id string, v int64) error {
			return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
				_, err := governance.InstallPaused(ctx, tx, installer, agent, id, v)
				return err
			})
		}
		if !errors.Is(install(container, version-1), governance.Conflict) || !errors.Is(install("other", version), governance.Conflict) {
			t.Fatal("stale version or wrong target accepted")
		}
		if err = install(container, version); err != nil {
			t.Fatal(err)
		}
	}
}
