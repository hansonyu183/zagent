package steps_test

import (
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5"
)

// Inspect the original registrations without giving execution keys to the caller.
func TestStep(t *testing.T) {
	ctx := t.Context()
	db, err := pgx.Connect(ctx, "dbname="+os.Getenv("ZA39_DATABASE"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	step := os.Getenv("ZA46_STEP")
	want := 4
	if step == "confirm" {
		want = 0
	}
	var total, waiting int
	err = db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE r.agent='buyer' AND r.confirmation_id=m.id AND m.state='waiting'
 AND m.decided_at IS NULL AND m.consumed_at IS NULL)
 FROM oit_ab_requests r FULL JOIN management_confirmations m USING(request_key)`).Scan(&total, &waiting)
	if err != nil {
		t.Fatal(err)
	}
	if total != want || waiting != want {
		t.Fatalf("expected %d waits, got %d of %d", want, waiting, total)
	}
	t.Logf("%d linked waits, no decision or consumption", waiting)
	if step != "" {
		err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			_, err := governance.SaveTemplate(ctx, tx, governance.Template{Name: "reader", Rules: map[string]string{
				"tool:oit": "allow", "operation:oit:sup.v_ab.by-number": step,
			}})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
