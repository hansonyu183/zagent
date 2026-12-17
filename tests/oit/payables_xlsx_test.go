package oittest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"testing"
)

const payableBase = "ebm/ebm_rep.pay/"

type payableRow struct {
	PartyID, Amount, Settled, Balance string
	Kind                              string
	BillID                            int64
	Count                             int
}

type payableView struct {
	Through        string
	Parties, Bills []payableRow
}

func (c acceptanceClient) book(view, through string, limit int) []payableRow {
	t := c.t
	fields := map[string]string{}
	if through != "" {
		fields["through"] = through
	}
	q := map[string]any{"domain": "party-ledgers", "kind": "DX", "view": view, "fields": fields, "limit": limit}
	var rows []payableRow
	seen := map[string]bool{}
	for {
		body, err := json.Marshal(q)
		must(t, err)
		req, err := http.NewRequest(http.MethodPost, Server+"/api/v1/"+payableBase+"books/"+view+"/read", bytes.NewReader(body))
		must(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-OIT-Ledger", c.ledger)
		req.Header.Set("X-OIT-Model-Version", os.Getenv("ZA45_MODEL"))
		req.Header.Set("Authorization", "Bearer "+c.Token)
		req.Header.Set("X-CSRF-Token", c.CSRF)
		res, err := http.DefaultClient.Do(req)
		must(t, err)
		var page struct {
			Data struct {
				Items []payableRow
				Next  string
			}
		}
		err = json.NewDecoder(res.Body).Decode(&page)
		res.Body.Close()
		if res.StatusCode != 200 || err != nil || page.Data.Items == nil {
			t.Fatalf("%s read failed: %d", view, res.StatusCode)
		}
		rows = append(rows, page.Data.Items...)
		next := page.Data.Next
		if next == "" {
			return rows
		}
		if seen[next] {
			t.Fatal("repeated browser cursor")
		}
		seen[next] = true
		q["after"] = next
	}
}

func (c acceptanceClient) openBills(through string) []payableRow {
	params := url.Values{}
	if through != "" {
		params.Set("through", through)
	}
	var bills []payableRow
	var after int64
	for {
		query := payableBase + "C/open"
		if len(params) != 0 {
			query += "?" + params.Encode()
		}
		var page struct {
			Items []payableRow
			Next  *struct{ ID int64 }
		}
		c.call(query, &bytes.Buffer{}, &page)
		for _, b := range page.Items {
			if b.Kind != "C" || b.BillID <= after {
				c.t.Fatal("unexpected bill or cursor")
			}
			bills = append(bills, b)
		}
		if page.Next == nil {
			return bills
		}
		if page.Next.ID <= after {
			c.t.Fatal("stalled cursor")
		}
		after = page.Next.ID
		params.Set("afterId", strconv.FormatInt(after, 10))
	}
}

func TestPayablesXLSX(t *testing.T) {
	dir := os.Getenv("ZA45_DIR")
	if dir == "" {
		t.Skip("run tests/oit/payables_xlsx.sh")
	}
	c := LoginAs(t, "east", "finance")
	var views []payableView
	for _, through := range []string{"", "20261216"} {
		v := payableView{Through: through, Parties: c.book("parties", through, 2), Bills: c.book("bills", through, 10)}
		if !slices.Equal(v.Bills, c.openBills(through)) {
			t.Fatal("native and browser bills differ")
		}
		views = append(views, v)
	}
	data, err := json.Marshal(views)
	must(t, err)
	check := exec.Command("python3", "-I", "payables_xlsx.py", c.ledger, "/api/v1/"+payableBase, dir, os.Getenv("ZA45_MODE"))
	check.Env = []string{"PATH=" + os.Getenv("PATH"), "PGHOST=" + dir, "PGDATABASE=postgres"}
	check.Stdin = bytes.NewReader(data)
	check.Stdout, check.Stderr = os.Stdout, os.Stderr
	must(t, check.Run())
}
