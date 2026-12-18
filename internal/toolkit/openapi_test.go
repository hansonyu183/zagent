package toolkit

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestOpenAPIConnections(t *testing.T) {
	for _, name := range []string{"inventory", "orders"} {
		t.Run(name, func(t *testing.T) {
			route := "/" + name + "/{id}"
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/"+name+"/A1" || r.URL.Query().Get("limit") != "1" || r.Header.Get("Authorization") != "Bearer "+name || r.Header.Get("X-Account") != "alice" {
					t.Error("unexpected request")
				}
				fmt.Fprint(w, `{"ok":true}`)
			}))
			defer srv.Close()
			doc := fmt.Sprintf(`{"openapi":"3.0.3","paths":{"%s":{"get":{"operationId":"lookup","parameters":[{"name":"id","in":"path","required":true},{"name":"limit","in":"query"}]}}}}`, route)
			a := APIConnection{Host: strings.TrimPrefix(srv.URL, "https://"), Token: name, Headers: map[string]string{"X-Account": "alice"}, Spec: t.TempDir() + "/api.json", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(doc))), Operations: map[string]string{"lookup": route}}
			if err := os.WriteFile(a.Spec, []byte(doc), 0600); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			req, err := a.request(ctx, apiQuery{Operation: "lookup", Params: map[string]string{"id": "A1", "limit": "1"}})
			if err != nil {
				t.Fatal(err)
			}
			got, err := readJSON(srv.Client().Transport, req)
			if err != nil || string(got) != `{"ok":true}` {
				t.Fatal(err)
			}
			for _, q := range []apiQuery{{Operation: "delete"}, {Operation: "lookup"}, {Operation: "lookup", Params: map[string]string{"id": "../other"}}, {Operation: "lookup", Params: map[string]string{"id": "A1", "url": "bad"}}} {
				if _, err := a.request(ctx, q); err == nil {
					t.Fatal("invalid operation")
				}
			}
			a.SHA256 = "stale"
			if _, err := a.request(ctx, apiQuery{Operation: "lookup", Params: map[string]string{"id": "A1"}}); err != dependency {
				t.Fatal("unverified spec")
			}
		})
	}
}
