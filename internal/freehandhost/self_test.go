package freehandhost_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestResolveSelf(t *testing.T) {
	phase := os.Getenv("ZA40_SELF")
	if phase != "enabled" && phase != "disabled" {
		t.Skip("requires tests.runtime.self")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	user := oit.Identity{Ledger: "trial", Operator: "worker"}
	deny := func(id oit.Identity) {
		t.Helper()
		scope, err := freehandhost.ResolveSelf(ctx, db, id)
		if !errors.Is(err, governance.Forbidden) || scope != (freehand.Scope{}) {
			t.Fatal("expected denial with empty scope", err)
		}
	}
	if phase == "disabled" {
		deny(user)
		return
	}
	scope, err := freehandhost.ResolveSelf(ctx, db, user)
	if err != nil || scope != (freehand.Scope{Ledger: "trial", Operator: "worker", Agent: "alice"}) {
		t.Fatal("personal target unavailable", err)
	}
	deny(oit.Identity{Ledger: "other", Operator: "worker"})
	deny(oit.Identity{Ledger: "trial", Operator: "manager"}) // active dedicated binding
	service, err := oit.New(ctx, db, os.Getenv("OIT_URL"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Stop(ctx, oit.Binding{Identity: user, Agent: "alice"}, oit.Unbound); err != nil {
		t.Fatal(err)
	}
	deny(user)
}
