package oit

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/tests/oit"
)

func TestABReference(t *testing.T) {
	if os.Getenv("ZA43_REFERENCE") != "1" {
		t.Skip("run tests/oit/identity.sh reference")
	}
	ctx := context.Background()
	db := toolDB(t)
	key := randomKey(t)
	s, err := NewToolService(ctx, db, oittest.Server, key, oittest.CallerKey)
	must(t, err)
	b := bindBuyer(t, ctx, s)
	path := os.Getenv("ZA39_BIN") + "/reference.sock"
	t.Setenv(ABReferenceSocket, path)
	if CheckABReference(ctx, b, b.Ledger, "AB-1") == nil {
		t.Fatal("accepted unavailable service")
	}
	cmd, _ := toolCommand(t, db, key, "-ab-reference")
	must(t, cmd.Start())
	t.Cleanup(func() {
		must(t, cmd.Process.Signal(os.Interrupt))
		must(t, cmd.Wait())
	})
	for n := 0; ; n++ {
		if _, err := os.Stat(path); err == nil {
			break
		}
		if n == 100 {
			t.Fatal("reference service unavailable")
		}
		time.Sleep(30 * time.Millisecond)
	}
	ledger := database(t, "_west")
	if oittest.ReceiptAmount(t, b.Ledger, ledger) != "22.50" {
		t.Fatal("independent baseline mismatch")
	}
	check := func(want bool) {
		t.Helper()
		if (CheckABReference(ctx, b, b.Ledger, "AB-1") == nil) != want {
			t.Fatalf("expected source permission %t", want)
		}
	}
	check(true)
	if CheckABReference(ctx, b, "east", "AB-1") == nil {
		t.Fatal("cross-ledger reference allowed")
	}
	other := b
	other.Operator = "manager"
	if CheckABReference(ctx, other, b.Ledger, "AB-1") == nil {
		t.Fatal("wrong operator allowed")
	}
	_, err = db.Exec(ctx, `UPDATE gov_templates SET rules='{"tool:oit":"allow","operation:oit:sup.v_ab.by-number":"confirm"}' WHERE name='reader'`)
	must(t, err)
	check(false)
	must(t, db.QueryRow(ctx, `SELECT 1 WHERE to_regclass('oit_ab_requests') IS NULL`).Scan(nil))
	_, err = db.Exec(ctx, `UPDATE gov_templates SET rules='{"tool:oit":"allow"}' WHERE name='reader'`)
	must(t, err)
	check(true)
	// Keep the voucher and role unchanged. Restrict visibility to a different creator.
	_, err = ledger.Exec(ctx, `INSERT INTO isolated.mup_user_limit VALUES (1,'worker','v_ab','visible_create_user_id');
 INSERT INTO isolated.mup_user_limit_val VALUES(1,'manager')`)
	must(t, err)
	check(false)
	login := oittest.LoginAs(t, b.Ledger, b.Operator)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, oittest.Server+"/api/v1/sup/v_ab/by-number/AB-1", nil)
	must(t, err)
	req.Header.Set("X-OIT-Ledger", b.Ledger)
	req.Header.Set("X-OIT-Client", "service")
	req.Header.Set("Authorization", "Bearer "+login.Token)
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("scope probe status %d", resp.StatusCode)
	}
	must(t, ledger.QueryRow(ctx, `SELECT 1 FROM isolated.ebs_v WHERE voucher_no='AB-1' AND create_user_id='worker'
 AND EXISTS(SELECT FROM isolated.mup_role_priv WHERE role_id='buyer' AND priv_obj_id='v_ab' AND actions='A')`).Scan(nil))
}
