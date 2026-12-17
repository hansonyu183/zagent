// Copied into the independent acceptance client in the disposable archive.
package oittest

import (
	"bytes"
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func RatedAmount(t *testing.T, db *pgxpool.Pool, operator, number string) string {
	c := LoginAs(t, "west", operator)
	var receipt struct{ Number, NativeAmount string }
	c.call("sup/v_ab/by-number/"+number, &bytes.Buffer{}, &receipt)
	var amount string
	must(t, db.QueryRow(context.Background(), `SELECT r.amount::text
        FROM isolated.ebs_v v JOIN isolated.ebs_vr r USING(voucher_id)
        WHERE v.voucher_no=$1 AND v.voucher_type='AB' AND v.create_user_id=$2`, number, operator).Scan(&amount))
	if receipt.Number != number || receipt.NativeAmount != amount {
		t.Fatal("independent API and ledger disagree")
	}
	return amount
}
