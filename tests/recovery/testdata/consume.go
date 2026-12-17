package management

import (
	"context"
	"errors"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"os"
	"testing"
)

func TestOldConfirmation(t *testing.T) {
	ctx := context.Background()
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	identities, err := oit.New(ctx, db, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	d := governance.Directory{Identities: identities}
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		enabled := true
		if _, err := d.Associate(ctx, tx, governance.Association{Agent: "buyer", Ledger: "west", Operator: "worker"}); err != nil {
			return err
		}
		if _, err := d.Activate(ctx, tx, governance.Activation{Agent: "buyer", Enabled: &enabled}); err != nil {
			return err
		}
		if _, err := governance.SaveTemplate(ctx, tx, governance.Template{Name: "reader", Rules: map[string]string{"tool:oit": "confirm", "operation:oit:sup.v_ab.by-number": "confirm"}}); err != nil {
			return err
		}
		_, err := governance.Assign(ctx, tx, governance.Assignment{Scope: "agent:buyer", Template: "reader"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	watch, err := WatchManager(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	store := Confirmations{DB: db, Ready: watch.Ready}
	if err := store.Consume(ctx, os.Getenv("ZA52_ID"), os.Getenv("ZA52_KEY")); !errors.Is(err, governance.Conflict) {
		t.Fatalf("expected missing approval conflict, got %v", err)
	}
}
