// Package abprobe confines live credentials, ledger data and independent
// comparisons to the tool side of the isolated confirmation test.
package abprobe

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Probe struct {
	t         *testing.T
	service   *oit.Service
	sources   map[string]*pgxpool.Pool
	digestKey [32]byte
}

func (p *Probe) check(err error) {
	p.t.Helper()
	if err != nil {
		p.t.Fatal(err)
	}
}

func New(t *testing.T, db *pgxpool.Pool, agent string) *Probe {
	ctx := context.Background()
	p := &Probe{t: t, sources: make(map[string]*pgxpool.Pool)}
	key := make([]byte, 32)
	_, err := rand.Read(key)
	p.check(err)
	_, err = rand.Read(p.digestKey[:])
	p.check(err)
	p.service, err = oit.NewToolService(ctx, db, oittest.Server, key, oittest.CallerKey)
	p.check(err)
	for _, ledger := range []string{"east", "west"} {
		source, err := pgxpool.New(ctx, "dbname="+os.Getenv("ZA39_DATABASE")+"_"+ledger)
		p.check(err)
		t.Cleanup(source.Close)
		p.sources[ledger] = source
		b := oit.Binding{Agent: agent, Identity: oit.Identity{Ledger: ledger, Operator: "worker"}}
		c := oittest.LoginAs(t, ledger, b.Operator)
		p.check(p.service.Reserve(ctx, b, oit.User, ledger == "east"))
		p.check(p.service.Connect(ctx, b, c.Token))
		p.check(p.service.Authorize(ctx, b, c.Token, c.CSRF))
	}
	return p
}

// Per-run keyed hashes keep low-entropy amounts and numbers in the fixture.
func (p *Probe) digest(value string) [32]byte {
	mac := hmac.New(sha256.New, p.digestKey[:])
	mac.Write([]byte(value))
	return [32]byte(mac.Sum(nil))
}

// Read uses one explicit ledger and no employee session. Only hashes of the
// single query argument and its read projection leave the tool fixture.
func (p *Probe) Read(ctx context.Context, b oit.Binding) (number, projection [32]byte, err error) {
	rows, err := p.service.Receipts(ctx, oit.Request{Agent: b.Agent, Ledgers: []string{b.Ledger}}, "AB-1")
	if err != nil {
		if len(rows) != 0 {
			p.t.Fatal("data returned on failed read")
		}
		return number, projection, err
	}
	if len(rows) != 1 || rows[0].Source != b.Identity || rows[0].NativeAmount != oittest.ReceiptAmount(p.t, b.Ledger, p.sources[b.Ledger]) {
		p.t.Fatal("tool identity or amount differs from independent API and SQL")
	}
	return p.digest(rows[0].Number), p.digest(rows[0].NativeAmount), nil
}

// Restrict only the fixture's authorization rows. Both ledgers keep their
// original voucher, so a missing record cannot explain a visibility denial.
func (p *Probe) Restrict(ledger string) {
	ctx := context.Background()
	db := p.sources[ledger]
	var status int
	switch ledger {
	case "east":
		_, err := db.Exec(ctx, `DELETE FROM isolated.mup_role_priv WHERE role_id='buyer' AND priv_obj_id='v_ab'`)
		p.check(err)
		status = 403
	case "west":
		_, err := db.Exec(ctx, `INSERT INTO isolated.mup_user_limit VALUES (1,'worker','v_ab','visible_create_user_id');
   INSERT INTO isolated.mup_user_limit_val VALUES (1,'manager')`)
		p.check(err)
		status = 404
	default:
		p.t.Fatal("unexpected ledger")
	}
	oittest.ReceiptRefusal(p.t, ledger, status)
	var role, hidden bool
	p.check(db.QueryRow(ctx, `SELECT
 EXISTS(SELECT FROM isolated.mup_role_priv WHERE role_id='buyer' AND priv_obj_id='v_ab' AND actions='A'),
 EXISTS(SELECT FROM isolated.mup_user_limit JOIN isolated.mup_user_limit_val USING(user_limit_id)
 WHERE user_id='worker' AND obj_id='v_ab' AND attr_id='visible_create_user_id' AND val='manager')
 FROM isolated.ebs_v WHERE voucher_id=1 AND voucher_no='AB-1' AND create_user_id='worker'`).Scan(&role, &hidden))
	if role != (ledger == "west") || hidden != (ledger == "west") {
		p.t.Fatal("unexpected source restrictions")
	}
	p.t.Logf("%s independent API %d, original voucher present", ledger, status)
}
