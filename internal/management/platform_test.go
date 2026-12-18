package management

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/principal"
	"github.com/hansonyu183/zagent/internal/signedproof"
	"github.com/jackc/pgx/v5/pgxpool"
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
	// A synthetic runtime isolates the signed transport from paid model calls.
	inbox, e := pgxpool.New(ctx, "dbname=za_messages")
	if e != nil {
		t.Fatal(e)
	}
	defer inbox.Close()
	if _, e = inbox.Exec(ctx, freehand.Schema); e != nil {
		t.Fatal(e)
	}
	pub, secret, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	r := firstsend.Receiver{MessageKey: pub, Platform: db, CheckSource: func(_ context.Context, s freehand.Scope, op, id, conv string) error {
		if s != scope {
			return governance.Forbidden
		}
		return nil
	}, Inbox: freehand.Inbox{DB: inbox, Command: func(ctx context.Context, agent string) *exec.Cmd {
		if agent != "alice" {
			t.Fatal("wrong recipient")
		}
		calls++
		return exec.CommandContext(ctx, "sh", "-c", `read line; echo '{"type":"session","session":"synthetic"}'; echo '{"type":"completed","session":"synthetic","usage":{},"reply":"ok"}'`)
	}}}
	now := time.Now().Unix()
	claims := map[string]any{"aud": "zagent.freehand", "purpose": "deliver", "channel": "chat", "subject": "worker", "messageId": "m", "conversationId": "c", "iat": now, "exp": now + 60}
	digest := (freehand.Message{Entry: "chat", Text: "hello"}).Fingerprint()
	claims["fingerprint"] = hex.EncodeToString(digest[:])
	proof, e := signedproof.Sign(secret, claims)
	if e != nil {
		t.Fatal(e)
	}
	for n := 0; n < 2; n++ {
		if e = r.DeliverPrepared(ctx, []byte(`{"messageId":"m","conversationId":"c","entry":"chat","text":"hello"}`), proof); e != nil {
			t.Fatal(e)
		}
	}
	if calls != 1 {
		t.Fatal("replayed execution")
	}
	delete(claims, "fingerprint")
	claims["purpose"] = "read"
	proof, e = signedproof.Sign(secret, claims)
	if e != nil {
		t.Fatal(e)
	}
	if got, e := r.Read(ctx, "m", "c", proof); e != nil || got != "ok" {
		t.Fatal(got, e)
	}
	who.Channel = "other"
	if _, e = freehandhost.ResolveSelf(ctx, db, who); e == nil {
		t.Fatal("foreign channel")
	}
	post("/governance/activate", `{"agent":"alice","enabled":false}`, 200)
	if _, e = r.Read(ctx, "m", "c", proof); e == nil {
		t.Fatal("read after disable")
	}
	who.Channel = "chat"
	if _, e = freehandhost.ResolveSelf(ctx, db, who); e == nil {
		t.Fatal("disabled user")
	}
	post("/governance/channel", `{"agent":"alice","channel":"","subject":""}`, 200)
}
