package memory_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/memory"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The isolated acceptance program supplies the platform database.
func platform(t *testing.T) *pgxpool.Pool {
	t.Helper()
	name := os.Getenv("ZA44_DATABASE")
	if name == "" {
		t.Skip("run tests.memory.acceptance")
	}
	db, err := pgxpool.New(context.Background(), "dbname="+name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if _, err := db.Exec(context.Background(), memory.Schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestSuspicious(t *testing.T) {
	for _, content := range []string{
		"sk-testabcd1234efgh", "AKIAIOSFODNN7EXAMPLE", "Bearer abcdefghijkl",
		"api_key: abcdef123", "password= hunter2", "密钥： abc12345",
		"ghp_abcdefghij0123456789abcdefghij01234567",
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	} {
		if !memory.Suspicious(content) {
			t.Errorf("credential not detected: %q", content)
		}
	}
	for _, content := range []string{
		"供应商 A 的发票月底统一核对", "remember to bring the receipt",
		"token 用量月底结算", "会议编号 2026-12-18", "sha256 已核对",
	} {
		if memory.Suspicious(content) {
			t.Errorf("false positive: %q", content)
		}
	}
}

func TestApplyFilterHistory(t *testing.T) {
	ctx := context.Background()
	db := platform(t)
	store := memory.Store{DB: db}
	agent := "mem-test-agent"
	if _, err := db.Exec(ctx, `DELETE FROM memory_entries WHERE agent=$1`, agent); err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	native := func(id, content string, revision int) memory.NativeEntry {
		return memory.NativeEntry{ID: id, Content: content, Revision: revision, Created: clock, Updated: clock}
	}
	prov := func(ctx context.Context, id string) (memory.Provenance, bool, error) {
		if id == "m2" {
			return memory.Provenance{
				Ledger: "west", Operator: "buyer", MessageID: "mm2", Conversation: "c1", Turn: 3,
				Sources: memory.SourceRef{Numbers: []string{"AB9"}, Payable: true},
			}, true, nil
		}
		return memory.Provenance{Ledger: "west", Operator: "buyer", MessageID: "mm" + id, Conversation: "c1", Turn: 1}, true, nil
	}
	stats, err := store.Apply(ctx, agent, []memory.NativeEntry{
		native("m1", "供应商 A 月底对账", 1),
		native("m2", "AB9 的金额待财务复核", 1),
		native("m3", "旧的临时备注", 1),
	}, prov)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Added != 3 || stats.Changed != 0 {
		t.Fatalf("unexpected stats %+v", stats)
	}
	var provenance string
	if err := db.QueryRow(ctx, `SELECT message_id FROM memory_entries WHERE agent=$1 AND id='m2'`, agent).Scan(&provenance); err != nil || provenance != "mm2" {
		t.Fatalf("provenance not attached: %q %v", provenance, err)
	}
	// Second pass: m1 unchanged, m2 advanced with new content, m3 deleted.
	stats, err = store.Apply(ctx, agent, []memory.NativeEntry{
		native("m1", "供应商 A 月底对账", 1),
		native("m2", "AB9 的金额财务已复核", 2),
	}, prov)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Changed != 1 || stats.Deleted != 1 {
		t.Fatalf("unexpected second pass %+v", stats)
	}
	history, err := store.History(ctx, agent, "m2")
	if err != nil || len(history) != 1 || history[0].Content != "AB9 的金额待财务复核" {
		t.Fatalf("history not preserved: %+v %v", history, err)
	}
	// Credential-shaped content never rests in the mirror.
	stats, err = store.Apply(ctx, agent, []memory.NativeEntry{native("m9", "api_key: abcdef123", 1)}, prov)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Refused != 1 {
		t.Fatalf("credential not refused: %+v", stats)
	}
	var content string
	var sealed bool
	if err := db.QueryRow(ctx, `SELECT content,sealed FROM memory_entries WHERE agent=$1 AND id='m9'`, agent).Scan(&content, &sealed); err != nil {
		t.Fatal(err)
	}
	if content != "" || !sealed {
		t.Fatalf("credential not quarantined: %q sealed=%v", content, sealed)
	}
	// Filter: owner sees own entries; revoked source drops; foreign scope
	// finds nothing at all.
	allow := func(context.Context, freehand.Scope, string) error { return nil }
	allowPay := func(context.Context, freehand.Scope) error { return nil }
	deny := func(context.Context, freehand.Scope, string) error { return memory.Forbidden }
	scope := freehand.Scope{Ledger: "west", Operator: "buyer", Agent: agent}
	refs, err := store.Filter(ctx, scope, allow, allowPay, []freehand.MemoryRef{{ID: "m1"}, {ID: "m2"}, {ID: "m9"}, {ID: "mx"}})
	if err != nil || len(refs) != 3 || refs[0].ID != "m1" || refs[1].ID != "m2" || refs[2].ID != "mx" {
		t.Fatalf("unexpected visible set: %+v %v", refs, err)
	}
	refs, err = store.Filter(ctx, scope, deny, allowPay, []freehand.MemoryRef{{ID: "m1"}, {ID: "m2"}})
	if err != nil || len(refs) != 1 || refs[0].ID != "m1" {
		t.Fatalf("revoked source still visible: %+v %v", refs, err)
	}
	refs, err = store.Filter(ctx, freehand.Scope{Agent: "someone-else"}, allow, allowPay, []freehand.MemoryRef{{ID: "m1"}})
	if err != nil || len(refs) != 0 {
		t.Fatalf("foreign scope read: %+v %v", refs, err)
	}
	// Sealed rows never appear in owner or admin listings.
	entries, err := store.List(ctx, agent)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Sealed || e.Deleted || e.ID == "m9" || e.ID == "m3" {
			t.Fatalf("hidden entry listed: %+v", e)
		}
	}
	if entries, err = store.Search(ctx, "", "供应商"); err != nil || len(entries) != 1 {
		t.Fatalf("admin search: %+v %v", entries, err)
	}
}
