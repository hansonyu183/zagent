package management

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

func personDB(t *testing.T, name, admin string) (*pgxpool.Pool, func(error)) {
	t.Helper()
	if os.Getenv("PGDATABASE") != name {
		t.Skip("see docs/management.md")
	}
	if os.Getenv("PGHOST") != "127.0.0.1" || os.Getenv("PGPORT") == "" || os.Getenv("ZA39_PORT") == "" {
		t.Fatal("requires dedicated loopback test ports")
	}
	t.Setenv("OIT_URL", oittest.Server)
	t.Setenv("OIT_ADMIN", admin)
	t.Setenv("ZAGENT_SOCKET", "")
	t.Setenv("ZAGENT_BACKUP_CONFIG", "")
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, "")
	check(err)
	t.Cleanup(db.Close)
	return db, check
}

func TestPerson(t *testing.T) {
	db, check := personDB(t, "za44person", "west:manager")
	ctx := context.Background()
	mux := http.NewServeMux()
	s := service{db: db, password: "fixture"}
	check(s.register(mux))
	server := httptest.NewServer(mux)
	defer server.Close()
	call := func(method, path, token, body string, want int) string {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		check(err)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := server.Client().Do(req)
		check(err)
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s got %d want %d", path, res.StatusCode, want)
		}
		if path == "/sessions" && want == 200 {
			var reply struct{ Token string }
			dec := json.NewDecoder(res.Body)
			dec.DisallowUnknownFields()
			check(dec.Decode(&reply))
			if reply.Token == "" {
				t.Fatal("missing session")
			}
			return reply.Token
		}
		return ""
	}
	login := func(ledger, operator string) string {
		return call("POST", "/sessions", "", `{"ledger":"`+ledger+`","operator":"`+operator+`","password":"abc123"}`, 200)
	}
	resolve := func(token string, want personScope, code int) {
		t.Helper()
		r := httptest.NewRequest("GET", "/?agent=bot&admin=true", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-OIT-Ledger", "west")
		w := httptest.NewRecorder()
		got, ok := s.person(w, r)
		if ok != (code == 200) || w.Code != code || got != want || w.Body.Len() != 0 {
			t.Fatalf("scope %+v ok %t status %d, want %+v %d", got, ok, w.Code, want, code)
		}
	}
	exec := func(q string) { t.Helper(); _, err := db.Exec(ctx, q); check(err) }
	exec(`INSERT INTO gov_agents(id,department,owner_id,ledger,operator,enabled) VALUES
 ('alice','test',NULL,'east','worker',true),('bob','test',NULL,'west','worker',true),
 ('bot','test','alice','east','manager',true)`)
	identities, err := oit.New(ctx, db, oittest.Server, nil, nil)
	check(err)
	alice := oit.Binding{Agent: "alice", Identity: oit.Identity{Ledger: "east", Operator: "worker"}}
	bob := oit.Binding{Agent: "bob", Identity: oit.Identity{Ledger: "west", Operator: "worker"}}
	bot := oit.Binding{Agent: "bot", Identity: oit.Identity{Ledger: "east", Operator: "manager"}}
	check(identities.Reserve(ctx, alice, oit.User, true))
	check(identities.Reserve(ctx, bob, oit.User, true))
	check(identities.Reserve(ctx, bot, oit.Dedicated, true))
	east, west, other := login("east", "worker"), login("west", "worker"), login("east", "manager")
	none := personScope{}
	resolve(east, none, 403)
	for _, b := range []oit.Binding{alice, bob, bot} {
		check(identities.Connect(ctx, b, oittest.LoginAs(t, b.Ledger, b.Operator).Token))
	}
	resolve(east, personScope{agent: "alice", actor: alice.Identity}, 200)
	resolve(west, personScope{agent: "bob", actor: bob.Identity}, 200)
	resolve(other, none, 403)
	call("POST", "/sessions", "", `{"ledger":"east","operator":"worker","password":"abc123","agent":"bot"}`, 400)
	call("GET", "/status", east, "", 403)
	call("POST", "/governance/agents", east, "{}", 403)
	local := call("POST", "/sessions", "", `{"operator":"admin","password":"fixture"}`, 200)
	admin := login("west", "manager")
	for token, id := range map[string]oit.Identity{local: {Operator: "admin"}, admin: {Ledger: "west", Operator: "manager"}} {
		resolve(token, personScope{admin: true, actor: id}, 200)
		call("GET", "/status", token, "", 200)
	}
	exec("UPDATE gov_agents SET enabled=false WHERE id='alice'")
	resolve(east, none, 403)
	ledger, err := pgxpool.New(ctx, "dbname=za44person_west")
	check(err)
	defer ledger.Close()
	state := func(operator, value string) {
		t.Helper()
		_, err := ledger.Exec(ctx, "UPDATE isolated.mup_user SET state=$2 WHERE user_id=$1", operator, value)
		check(err)
	}
	state("worker", "X")
	resolve(west, none, 401)
	state("worker", "A")
	west = login("west", "worker")
	resolve(west, personScope{agent: "bob", actor: bob.Identity}, 200)
	check(identities.Stop(ctx, bob, oit.Unbound))
	resolve(west, none, 403)
	state("manager", "X")
	resolve(admin, none, 401)
	call("GET", "/status", admin, "", 401)
	call("DELETE", "/sessions", local, "", 204)
	resolve(local, none, 401)
}

func bindPerson(t *testing.T, db *pgxpool.Pool, b oit.Binding, check func(error)) *oit.Service {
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
