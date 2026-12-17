package local

import (
	"context"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestInboxReady(t *testing.T) {
	if os.Getenv("ZA44_PRIVATE_PROBE") != "1" {
		t.Skip("requires tests.runtime.inbox_probe")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	db, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Release()
	apply := func(sql string) {
		t.Helper()
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want bool) {
		t.Helper()
		if inboxReady(ctx, db) != want {
			t.Fatalf("expected ready=%t", want)
		}
	}
	// Start with the actual text upgrade fixture. Recreate the last pre-memory
	// shape and use only the adapter's migration to bring it forward.
	check(true)
	apply("ALTER TABLE freehand_messages DROP COLUMN memory_version, DROP COLUMN preferences")
	check(false)
	apply(freehand.Schema)
	check(true)
	for _, change := range []string{
		"ALTER TABLE freehand_messages RENAME memory_version TO missing",
		"ALTER TABLE freehand_messages RENAME preferences TO missing",
		"ALTER TABLE freehand_messages ALTER memory_version DROP DEFAULT",
		"ALTER TABLE freehand_messages ALTER preferences TYPE json",
		"DROP INDEX freehand_revisions",
		"DROP INDEX freehand_revisions; CREATE INDEX freehand_revisions ON freehand_messages(ledger,operator_id,agent,memory_version) WHERE preferences IS NOT NULL",
		"DROP INDEX freehand_revisions; CREATE UNIQUE INDEX freehand_revisions ON freehand_messages(message_id) WHERE preferences IS NOT NULL",
		"DROP INDEX freehand_revisions; CREATE UNIQUE INDEX freehand_revisions ON freehand_messages(ledger,operator_id,agent,memory_version) WHERE false",
		"DROP INDEX freehand_pending",
		"SET TRANSACTION READ ONLY",
	} {
		apply("BEGIN")
		apply(change)
		if inboxReady(ctx, db) {
			t.Fatal("unexpected readiness after", change)
		}
		apply("ROLLBACK")
	}
	apply("CREATE ROLE inbox_host; GRANT SELECT,INSERT,UPDATE ON freehand_messages TO inbox_host; SET ROLE inbox_host")
	check(true)
	for _, priv := range []string{"SELECT", "INSERT", "UPDATE"} {
		apply("BEGIN; RESET ROLE; REVOKE " + priv + " ON freehand_messages FROM inbox_host; SET ROLE inbox_host")
		if inboxReady(ctx, db) {
			t.Fatal("ready without", priv)
		}
		apply("ROLLBACK")
	}
}
