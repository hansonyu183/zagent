package oittest

import (
	"bytes"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
)

const payableBase = "ebm/ebm_rep.pay/"

type payableRow struct {
	PartyID, Amount, Settled, Balance string

	BillID int64
}

// CheckOpenBills reads the service representation independently of Freehand.
func (c acceptanceClient) CheckOpenBills(through string, raw json.RawMessage) {
	var received []payableRow
	must(c.t, json.Unmarshal(raw, &received))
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
			Items []struct {
				payableRow
				Kind string
			}
			Next *struct{ ID int64 }
		}
		c.call(query, &bytes.Buffer{}, &page)
		for _, b := range page.Items {
			if b.Kind != "C" || b.BillID <= after {
				c.t.Fatal("unexpected bill or cursor")
			}
			bills = append(bills, b.payableRow)
		}
		if page.Next == nil {
			if !slices.Equal(received, bills) {
				c.t.Fatal("Freehand and service bills differ")
			}
			return
		}
		if page.Next.ID <= after {
			c.t.Fatal("stalled cursor")
		}
		after = page.Next.ID
		params.Set("afterId", strconv.FormatInt(after, 10))
	}
}
