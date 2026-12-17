package oit

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestScopedBills(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/ebm/ebm_rep.pay/C/open" || r.Header.Get("X-OIT-Ledger") != "east" || r.Header.Get("X-OIT-Delegation-Key") != "" {
			t.Error("incorrect business request")
		}
		if r.URL.Query().Get("afterId") == "" {
			fmt.Fprint(w, `{"items":[],"next":{"id":4}}`)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer a", "Bearer b":
			fmt.Fprint(w, `{"items":[{"billId":5,"partyId":"P","balance":"2","dueDate":"20260101"}]}`)
		default:
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	s := Service{endpoint: srv.URL}
	a, e := s.openBills(context.Background(), "east", "a")
	if e != nil {
		t.Fatal(e)
	}
	b, e := s.openBills(context.Background(), "east", "b")
	if e != nil {
		t.Fatal(e)
	}
	if ok, e := overlap(a, b, "20260102"); !ok || e != nil {
		t.Fatal("missing overlap")
	}
	b[0].BillID++
	if ok, _ := overlap(a, b, "20260102"); ok {
		t.Fatal("unshared")
	}
	if _, e = s.openBills(context.Background(), "east", "revoked"); e != ErrDenied {
		t.Fatal(e)
	}
}
