package management

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/oit"
)

// A real management login and binding with a recording host client. No Inbox access.
func TestMemoryAccess(t *testing.T) {
	db, check := personDB(t, "za44access", "")
	ctx := context.Background()
	b := oit.Binding{Agent: "alice", Identity: oit.Identity{Ledger: "east", Operator: "worker"}}
	calls := 0
	read := func(_ context.Context, target string, self oit.Identity, admin bool) (int64, map[string]string, error) {
		calls++
		if target != b.Agent || (!admin && self != b.Identity) || (admin && self != (oit.Identity{})) {
			t.Fatal("wrong host scope")
		}
		if calls == 3 {
			return 0, nil, governance.Forbidden
		}
		return 2, map[string]string{"语言": "中文"}, nil
	}
	mux := http.NewServeMux()
	check(Register(mux, db, "fixture", read))
	_, err := db.Exec(ctx, "INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES('alice','test','east','worker',true)")
	check(err)
	ids, err := oit.New(ctx, db, oittest.Server, nil, nil)
	check(err)
	check(ids.Reserve(ctx, b, oit.User, true))
	check(ids.Connect(ctx, b, oittest.LoginAs(t, b.Ledger, b.Operator).Token))
	call := func(method, path, body, token string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		r.Header.Set("X-OIT-Ledger", "west")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("X-Operation-ID") == "" || (want != 200 && w.Body.Len() != 0) {
			t.Fatalf("%s got %d want %d", path, w.Code, want)
		}
		if path == "/sessions" {
			var result struct{ Token string }
			check(json.Unmarshal(w.Body.Bytes(), &result))
			return result.Token
		}
		if want == 200 && (w.Header().Get("Cache-Control") != "no-store" || strings.TrimSpace(w.Body.String()) != `{"preferences":{"语言":"中文"},"version":2}`) {
			t.Fatal("wrong projection")
		}
		return ""
	}
	employee := call("POST", "/sessions", `{"ledger":"east","operator":"worker","password":"abc123"}`, "", 200)
	admin := call("POST", "/sessions", `{"operator":"admin","password":"fixture"}`, "", 200)
	const path = "/memory/alice"
	call("GET", path, "", "", 401)
	call("GET", "/memory/bob", "", employee, 403)
	call("GET", path+"?admin=true", "", employee, 400)
	call("GET", path, "", employee, 200)
	check(ids.Stop(ctx, b, oit.Unbound))
	call("GET", path, "", employee, 403)
	call("GET", path, "", admin, 200)
	call("GET", path, "", admin, 403)
	if calls != 3 {
		t.Fatal("unexpected host access")
	}
	check(db.QueryRow(ctx, `SELECT 1 FROM management_operations WHERE action='GET /memory/{agent}' AND code=200
 GROUP BY action HAVING count(*)=2 AND count(DISTINCT actor)=2 AND bool_and(status ~ '^[0-9a-f]{64}$')`).Scan(nil))
}
