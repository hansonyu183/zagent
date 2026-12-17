package management

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A real management login and binding with a recording host client. No Inbox access.
func TestMemoryAccess(t *testing.T) {
	db, check := personDB(t, "za44access", "")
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
	ids := bindEmployee(t, db, b, check)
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
	check(ids.Stop(context.Background(), b, oit.Unbound))
	call("GET", path, "", employee, 403)
	call("GET", path, "", admin, 200)
	call("GET", path, "", admin, 403)
	if calls != 3 {
		t.Fatal("unexpected host access")
	}
	check(db.QueryRow(context.Background(), `SELECT 1 FROM management_operations WHERE action='GET /memory/{agent}' AND code=200
 GROUP BY action HAVING count(*)=2 AND count(DISTINCT actor)=2 AND bool_and(status ~ '^[0-9a-f]{64}$')`).Scan(nil))
}

func bindEmployee(t *testing.T, db *pgxpool.Pool, b oit.Binding, check func(error)) *oit.Service {
	t.Helper()
	ctx := context.Background()
	_, err := db.Exec(ctx, "INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES($1,'test',$2,$3,true)", b.Agent, b.Ledger, b.Operator)
	check(err)
	ids, err := oit.New(ctx, db, oittest.Server, nil, nil)
	check(err)
	check(ids.Reserve(ctx, b, oit.User, true))
	check(ids.Connect(ctx, b, oittest.LoginAs(t, b.Ledger, b.Operator).Token))
	return ids
}

// Exercise both shipped clients against the same audited service. The host
// responses are synthetic, never a connection to the private Inbox.
func TestMemoryClients(t *testing.T) {
	db, check := personDB(t, "za44ui", "")
	mux := http.NewServeMux()
	read := func(_ context.Context, target string, _ oit.Identity, _ bool) (int64, map[string]string, error) {
		switch target {
		case "alice":
			return 2, map[string]string{"语言": "中文"}, nil
		case "empty":
			return 3, map[string]string{}, nil
		default:
			return 0, nil, io.ErrClosedPipe
		}
	}
	check(Register(mux, db, "fixture", read))
	bindEmployee(t, db, oit.Binding{Agent: "alice", Identity: oit.Identity{Ledger: "east", Operator: "worker"}}, check)
	mux.Handle("/", http.FileServer(http.Dir("../../web/dist")))
	server := httptest.NewServer(mux)
	defer server.Close()
	cmd := exec.Command("node", "../../web/memory-test.mjs", server.URL)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	check(err)
	pairs := strings.Fields(string(out))
	if len(pairs) != 15 {
		t.Fatal("missing audit IDs")
	}
	for i := 0; i < len(pairs); i += 3 {
		check(db.QueryRow(context.Background(), `SELECT 1 FROM management_operations w JOIN management_operations c USING(actor,action,code,status)
 WHERE w.id=$1 AND c.id=$2 AND w.id<>c.id AND action='GET /memory/{agent}' AND code::text=$3`, pairs[i], pairs[i+1], pairs[i+2]).Scan(nil))
	}
}
