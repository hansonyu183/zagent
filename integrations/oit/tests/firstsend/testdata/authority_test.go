package channel_test

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/integrations/oit/authority"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func database(t *testing.T, dsn string) *sql.DB {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func server(t *testing.T, ledger, name string, reports bool) (authority.Client, string) {
	t.Helper()
	root := os.Getenv("PGHOST")
	config := t.TempDir() + "/config"
	raw, _ := json.Marshal(map[string]any{"listen": "127.0.0.1:0", "ledgers": []any{map[string]any{"id": ledger, "driver": "postgres", "schema": "isolated", "dsn": "dbname=" + name, "reports": reports, "partyLedgers": reports}}})
	if err := os.WriteFile(config, raw, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(root+"/oit", "-config", config)
	logs, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Signal(os.Interrupt); cmd.Wait() })
	line, err := bufio.NewReader(logs).ReadString('\n')
	_, addr, ok := strings.Cut(strings.TrimSpace(line), "OIT listening on ")
	if !ok || err != nil {
		t.Fatal("server startup", line, err)
	}
	h, err := authority.New(addr)
	if err != nil {
		t.Fatal(err)
	}
	return h, "http://" + addr
}

func online(t *testing.T, h authority.Client, ledger, user string) *http.Request {
	session, who, err := h.Login(t.Context(), ledger, user, "abc123")
	if err != nil || who.Operator != user {
		t.Fatal("login", err)
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("X-OIT-Ledger", ledger)
	r.Header.Set("Authorization", "Bearer "+session.Token)
	r.Header.Set("X-CSRF-Token", session.CSRFToken)
	return authority.WithSession(r)
}

func state(t *testing.T, s string) {
	if _, err := database(t, "dbname=east").Exec("UPDATE isolated.mup_user SET state=$1 WHERE user_id='worker'", s); err != nil {
		t.Fatal(err)
	}
}
