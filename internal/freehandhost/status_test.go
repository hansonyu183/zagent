package freehandhost_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/principal"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPersonalWake(t *testing.T) {
	phase := os.Getenv("ZA40_WAKE")
	if phase == "" {
		t.Skip("requires tests.runtime.wake")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	user := principal.Identity{Channel: "trial", Subject: "worker"}
	check := func(got sandbox.FreehandState, err error, want sandbox.FreehandState) {
		t.Helper()
		if err != nil || got != want {
			t.Fatalf("%s got %+v, %v, want %+v", phase, got, err, want)
		}
	}
	ready := sandbox.FreehandState{Running: true, AdapterReady: true}
	switch phase {
	case "install":
		// The fixture owns this fresh, channel-free user sandbox through commit.
		f := sandbox.FreehandInstaller{Socket: os.Getenv("ZAGENT_SOCKET"), Image: os.Getenv("ZAGENT_IMAGE"), Gateway: os.Getenv("ZAGENT_FREEHAND_GATEWAY"), Adapter: governance.FreehandAdapter, FrameworkVersion: "0.1.5"}
		err = f.FirstInstall(ctx, "alice", 1, 512, 256, func(private context.Context, cid string) error {
			return pgx.BeginFunc(private, db, func(tx pgx.Tx) error {
				_, err := governance.InstallPaused(private, tx, f, "alice", cid, 1)
				return err
			})
		})
		if err != nil {
			t.Fatal(err)
		}
	case "cold":
		if _, err := freehandhost.Wake(ctx, db, principal.Identity{Channel: "trial", Subject: "manager"}); !errors.Is(err, governance.Forbidden) {
			t.Fatal("dedicated binding not denied", err)
		}
		state, err := freehandhost.Status(ctx, db, user)
		check(state, err, sandbox.FreehandState{})
	case "wake":
		state, err := freehandhost.Wake(ctx, db, user)
		check(state, err, ready)
	case "hot", "busy":
		state, err := freehandhost.Status(ctx, db, user)
		ready.AdapterReady = phase == "hot"
		check(state, err, ready)
	case "revoked":
		if _, err := freehandhost.Wake(ctx, db, user); !errors.Is(err, governance.Forbidden) {
			t.Fatal("shell revocation not enforced", err)
		}
	case "pending":
		if _, err := freehandhost.Status(ctx, db, user); !errors.Is(err, governance.Conflict) {
			t.Fatal("stale status not refused", err)
		}
		if _, err := freehandhost.Wake(ctx, db, user); !errors.Is(err, governance.Conflict) {
			t.Fatal("stale installation not refused", err)
		}
	default:
		t.Fatal(phase)
	}
}
