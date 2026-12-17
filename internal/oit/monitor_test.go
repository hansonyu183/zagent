package oit

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPlanOnly(t *testing.T) {
	key, secret := strings.Repeat("af", 32), strings.Repeat("be", 32)
	m := Binding{Agent: "monitor", Identity: Identity{Ledger: "east", Operator: "dedicated"}}
	r := Binding{Agent: "person", Identity: Identity{Ledger: "east", Operator: "recipient"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		var body map[string]string
		if q.Method != "POST" || q.URL.RequestURI() != "/api/v1/_agent/payable-monitor" || q.Header.Get("X-OIT-Agent-Key") != key || q.Header.Get("Authorization") != "" || q.Header.Get("X-OIT-Ledger") != "east" || q.Header.Get("X-OIT-Client") != "service" || json.NewDecoder(q.Body).Decode(&body) != nil {
			t.Error("bad monitor request")
			w.WriteHeader(400)
			return
		}
		if body["plan"] == "revoked" {
			w.WriteHeader(403)
			return
		}
		if !maps.Equal(body, map[string]string{"agent": "monitor", "operator": "dedicated", "recipient": "person", "recipientOperator": "recipient", "plan": "due", "credential": secret}) {
			t.Error("wrong pair")
		}
		w.Write([]byte(`{"day":"20260131","match":true}`))
	}))
	defer srv.Close()
	s := Service{endpoint: srv.URL}
	if match, err := s.PayableMatch(context.Background(), m, r, "due", key, secret); !match || err != nil {
		t.Fatal(err)
	}
	if match, err := s.PayableMatch(context.Background(), m, r, "revoked", key, secret); match || err == nil {
		t.Fatal("revoked")
	}
	if _, err := s.PayableMatch(context.Background(), m, r, "due", key, key); err == nil {
		t.Fatal("reused key")
	}
}
