package oit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAACheckPhase(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || (r.URL.Path != "/api/v1/sup/v_ab/permissions" && r.URL.Path != "/api/v1/sup/v_ab/results") || r.Header.Get("X-OIT-Client") != "service" || r.Header.Get("X-OIT-Ledger") != "east" || r.Header.Get("X-CSRF-Token") != "csrf" || r.Header.Get("Authorization") != "Bearer proof" {
			t.Error("wrong AA verifier")
			w.WriteHeader(403)
			return
		}
		w.Write([]byte(`{"verified":"permission"}`))
	}))
	defer server.Close()
	s := Service{endpoint: server.URL}
	p := BrowserSession{Binding: Binding{Identity: Identity{Ledger: "east"}}, CSRF: "csrf", Token: "proof"}
	q := AACheck{Phase: "permission", Action: "create-from-aa", Number: "AB-1", SourceNumber: "AA-1", SourceID: 1, SourceItemID: 1, Date: "20260101", Quantity: "2"}
	if err := s.CheckAA(context.Background(), p, q); err != nil {
		t.Fatal(err)
	}
	q.Phase = "result"
	if err := s.CheckAA(context.Background(), p, q); err != ErrUnavailable {
		t.Fatal("permission mistaken for result")
	}
}
