package recovery

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/internal/toolkit"
	"os"
	"path/filepath"
	"testing"
)

// Isolated recovery process. No tool credentials.
func TestABHistory(t *testing.T) {
	ctx := context.Background()
	check, pool := recoveryFixture(t, ctx)
	name, dir, target := os.Getenv("PGDATABASE"), os.Getenv("ZA52_DIR"), os.Getenv("ZA52_TARGET")
	if target == "" {
		src := pool(name)
		_, err := src.Exec(ctx, sandbox.Schema+toolkit.Schema+scheduler.Schema+schema)
		check(err)
		check((&Service{DB: src}).dump(ctx, dir))
		return
	}
	data, err := os.ReadFile(filepath.Join(dir, "platform.dump"))
	check(err)
	snapshot := fmt.Sprintf("%x", sha256.Sum256(data))
	check(restoreDatabase(ctx, snapshot, dir, target))
	dst := pool(target)
	check(dst.QueryRow(ctx, `SELECT 1 FROM gov_agents a JOIN sandbox_holds h ON h.agent=a.id
 WHERE a.id='buyer' AND NOT a.enabled AND a.ledger IS NULL AND a.operator IS NULL AND h.phase='quarantined'
 AND NOT EXISTS(SELECT FROM oit_ab_requests) AND NOT EXISTS(SELECT FROM management_confirmations)
 AND NOT EXISTS(SELECT FROM oit_bindings) AND NOT EXISTS(SELECT FROM gov_assignments)`).Scan(nil))
	check(Reconcile(ctx, target, name, snapshot, "buyer", ""))
}
