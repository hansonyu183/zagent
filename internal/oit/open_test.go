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
		case "Bearer a":
			fmt.Fprint(w, `{"items":[{"billId":5,"partyId":"P","balance":"2","dueDate":"20260101"}]}`)
		default:
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	s := Service{endpoint: srv.URL}
	ctx := context.Background()
	a, e := s.openPage(ctx, "east", "a", Filter{})
	if e != nil || a.Next == nil || a.Next.ID != 4 {
		t.Fatal(a, e)
	}
	b, e := s.openPage(ctx, "east", "a", Filter{AfterID: a.Next.ID})
	if e != nil || len(b.Items) != 1 || b.Items[0].BillID != 5 {
		t.Fatal(b, e)
	}
	for _, f := range []Filter{{Limit: 101}, {Through: "20261301"}, {AfterID: -1}} {
		if f.Valid() {
			t.Fatal(f)
		}
	}
	if _, e = s.openPage(ctx, "east", "revoked", Filter{AfterID: 4}); e != ErrDenied {
		t.Fatal(e)
	}
}
