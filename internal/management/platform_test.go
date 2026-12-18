package management

import (
	"context"
	"encoding/json"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/principal"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestStandalone(t *testing.T) {
	if os.Getenv("PGDATABASE") != "za_standalone" || os.Getenv("ZA_STANDALONE") != "1" {
		t.Skip("tests/management/standalone.sh")
	}
	ctx := context.Background()
	db, e := pgxpool.New(ctx, "")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	mux := http.NewServeMux()
	if e = Register(mux, db, "synthetic"); e != nil {
		t.Fatal(e)
	}
	var login struct{ Token string }
	post := func(path, body string, want int) string {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+login.Token)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %d want %d", path, w.Code, want)
		}
		return w.Body.String()
	}
	post("/sessions", `{"operator":"admin","password":"wrong"}`, 401)
	if json.Unmarshal([]byte(post("/sessions", `{"operator":"admin","password":"synthetic"}`, 200)), &login) != nil || login.Token == "" {
		t.Fatal("login")
	}
	post("/governance/create", `{"kind":"user","id":"alice"}`, 200)
	post("/governance/activate", `{"agent":"alice","enabled":true}`, 200)
	tx, e := db.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if e = governance.LockInstallTarget(ctx, tx, "alice"); e != nil {
		t.Fatal(e)
	}
	tx.Rollback(ctx)
	post("/governance/create", `{"kind":"dedicated","id":"bot","owner":"alice","department":"sales"}`, 200)
	link := `{"agent":"alice","channel":"chat","subject":"worker"}`
	post("/governance/channel", link, 409)
	post("/governance/activate", `{"agent":"alice","enabled":false}`, 200)
	post("/governance/channel", link, 200)
	post("/governance/create", `{"kind":"user","id":"bob","channel":"chat","subject":"worker"}`, 409)
	post("/governance/activate", `{"agent":"alice","enabled":true}`, 200)
	who := principal.Identity{Channel: "chat", Subject: "worker"}
	scope, e := freehandhost.ResolveSelf(ctx, db, who)
	if e != nil || scope.Agent != "alice" {
		t.Fatal(scope, e)
	}
	who.Channel = "other"
	if _, e = freehandhost.ResolveSelf(ctx, db, who); e == nil {
		t.Fatal("foreign channel")
	}
	post("/governance/activate", `{"agent":"alice","enabled":false}`, 200)
	who.Channel = "chat"
	if _, e = freehandhost.ResolveSelf(ctx, db, who); e == nil {
		t.Fatal("disabled user")
	}
	post("/governance/channel", `{"agent":"alice","channel":"","subject":""}`, 200)
}
