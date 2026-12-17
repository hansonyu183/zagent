package oittest

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"testing"
)

// TestPayablesXLSX uses the online acceptance client, never an Agent grant.
func TestPayablesXLSX(t *testing.T) {
	dir := os.Getenv("ZA45_DIR")
	if dir == "" {
		t.Skip("run tests/oit/payables_xlsx.sh")
	}
	c := LoginAs(t, "east", "finance")
	const path = "ebm/ebm_rep.pay/C/open"
	type bill struct {
		BillID                         int64
		Kind, Amount, Settled, Balance string
	}
	var bills []bill
	var after int64
	for {
		query := path
		if after != 0 {
			query += "?afterId=" + strconv.FormatInt(after, 10)
		}
		var page struct {
			Items []bill
			Next  *struct{ ID int64 }
		}
		c.call(query, &bytes.Buffer{}, &page)
		for _, b := range page.Items {
			if b.Kind != "C" || b.BillID <= after {
				t.Fatal("unexpected bill or cursor")
			}
			bills = append(bills, b)
		}
		if page.Next == nil {
			break
		}
		if page.Next.ID <= after {
			t.Fatal("stalled cursor")
		}
		after = page.Next.ID
	}
	data, err := json.Marshal(bills)
	must(t, err)
	check := exec.Command("python3", "-I", "payables_xlsx.py", c.ledger, "/api/v1/"+path, dir)
	check.Env = []string{"PATH=" + os.Getenv("PATH"), "PGHOST=" + dir, "PGDATABASE=postgres"}
	check.Stdin = bytes.NewReader(data)
	check.Stdout, check.Stderr = os.Stdout, os.Stderr
	must(t, check.Run())
}
