package freehandhost_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/principal"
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
	user := principal.Identity{Channel: "trial", Subject: "worker"}
	deny := func(id principal.Identity) {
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
	if err != nil || scope != (freehand.Scope{Channel: "trial", Subject: "worker", Agent: "alice"}) {
		t.Fatal("personal target unavailable", err)
	}
	deny(principal.Identity{Channel: "other", Subject: "worker"})
	deny(principal.Identity{Channel: "trial", Subject: "manager"}) // active dedicated binding
	if _, err := db.Exec(ctx, "UPDATE gov_agents SET enabled=false WHERE id='alice'"); err != nil {
		t.Fatal(err)
	}
	deny(user)
}
