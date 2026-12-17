package source_test

import (
	"context"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/freehandhost/disclosure"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestEmployeeSource(t *testing.T) {
	ctx := t.Context()
	pool := func(name string) *pgxpool.Pool {
		db, err := pgxpool.New(ctx, "dbname="+name)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		return db
	}
	platform, history := pool(os.Getenv("ZA39_DATABASE")), pool("inbox")
	_, err := history.Exec(ctx, freehand.Schema+`
 INSERT INTO freehand_messages(ledger,operator_id,message_id,agent,conversation,fingerprint,native_session,turn,reply,ab_number)
 VALUES ('west','worker','first','buyer','one','x','native',1,'first','AB-1'),
 ('west','worker','next','buyer','one','y','native',2,'violet',NULL),
 ('west','worker','other','buyer','two','z','control',1,'green','AB-2')
 ON CONFLICT DO NOTHING`)
	if err != nil {
		t.Fatal(err)
	}
	who := oit.Identity{Ledger: "west", Operator: "worker"}
	allowed := true
	b := disclosure.EmployeeSource(platform, history, who, func(_ context.Context, s freehand.Scope, op, id, conversation string) error {
		if !allowed || op != "read" || s != (freehand.Scope{Ledger: "west", Operator: "worker", Agent: "buyer"}) || (id != "next" || conversation != "one") && (id != "other" || conversation != "two") {
			return governance.Forbidden
		}
		return nil
	})
	read := func(id, conversation, want string) {
		t.Helper()
		got, err := b.Read(ctx, id, conversation)
		if got != want || (err == nil) != (want != "") {
			t.Fatalf("unexpected authorization for %s: %v", id, err)
		}
	}
	if os.Getenv("ZA40_ALLOW") == "true" {
		read("next", "one", "violet")
	} else {
		read("next", "one", "")
	}
	if os.Getenv("ZA40_ALLOW") == "true" || os.Getenv("ZA40_PARTIAL") == "true" {
		read("other", "two", "green")
		allowed = false
		read("other", "two", "")
	}
}
