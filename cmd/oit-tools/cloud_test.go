package main

import (
	"encoding/csv"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/internal/oit"
)

func TestCloudCSV(t *testing.T) {
	row := oit.OpenItem{PartyID: "=test", Amount: "32.50", Settled: "1", Balance: "31.50", Count: 1}
	bill := row
	bill.BillID = 79
	data := cloudCSV("east", []dxSheet{{"20261217", []oit.OpenItem{row}, []oit.OpenItem{bill}}})
	records, err := csv.NewReader(strings.NewReader(string(data))).ReadAll()
	if err != nil || len(records) != 3 {
		t.Fatal(err)
	}
	for i, view := range []string{"parties", "bills"} {
		r := records[i+1]
		if r[0] != "east" || r[2] != "20261217" || r[4] != "/api/v1/ebm/ebm_rep.pay/books/"+view+"/read" || r[5] != "'=test" || r[10] != "31.50" {
			t.Fatal("invalid DX source")
		}
	}
	if records[1][6] != "1" || records[2][7] != "79" {
		t.Fatal("lost bill reference")
	}
}
