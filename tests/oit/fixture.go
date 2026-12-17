// Package oittest runs the isolated synthetic ledger acceptance fixture.
package oittest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

var address = "127.0.0.1:" + os.Getenv("ZA39_PORT")
var Server = "http://" + address

// Only the isolated harness supplies the temporary binary and four databases.
var upstream *exec.Cmd
var CallerKey string
var audit bytes.Buffer

func Start() error {
	addr, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	addr.Close()
	dir := os.Getenv("ZA39_BIN")
	upstream = exec.Command(dir+"/oit", "-config", dir+"/config")
	upstream.Env = append(os.Environ(), "OIT_AGENT_DSN=dbname="+os.Getenv("ZA39_DATABASE")+"_grants", "OIT_AGENT_KEY="+CallerKey)
	upstream.Stderr = &audit
	if err := upstream.Start(); err != nil {
		return err
	}
	for n := 0; n < 100; n++ {
		resp, err := http.Get(Server + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	Stop()
	return errors.New("oit-go startup failed")
}

func Stop() {
	if upstream != nil {
		upstream.Process.Signal(os.Interrupt)
		upstream.Wait()
		upstream = nil
	}
}

func Run(m *testing.M) {
	if os.Getenv("ZA39_DATABASE") == "" {
		os.Exit(m.Run())
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(err)
	}
	CallerKey = hex.EncodeToString(key)
	if err := Start(); err != nil {
		panic(err)
	}
	code := m.Run()
	Stop()
	if bytes.Contains(audit.Bytes(), []byte(CallerKey)) {
		panic("caller key in audit")
	}
	os.Exit(code)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// StartReference waits for the isolated tool socket and owns the server until test cleanup.
func StartReference(t *testing.T, cmd *exec.Cmd, path string) {
	t.Helper()
	must(t, cmd.Start())
	t.Cleanup(func() {
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Error(err)
		}
		must(t, cmd.Wait())
	})
	for n := 0; ; n++ {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if n == 100 {
			t.Fatal("reference service unavailable")
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func ToolStream[T any](t *testing.T, cmd *exec.Cmd) func(any) T {
	t.Helper()
	in, err := cmd.StdinPipe()
	must(t, err)
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	t.Cleanup(func() { in.Close(); must(t, cmd.Wait()) })
	responses := json.NewDecoder(out)
	responses.DisallowUnknownFields()
	return func(q any) T {
		t.Helper()
		must(t, json.NewEncoder(in).Encode(q))
		var r T
		must(t, responses.Decode(&r))
		return r
	}
}

// Separate acceptance client. Never pass login passwords to the binding service.
type acceptanceClient struct {
	t                   *testing.T
	ledger, Token, CSRF string
}

func (c acceptanceClient) call(path string, body *bytes.Buffer, out any) {
	t := c.t
	t.Helper()
	method := "GET"
	if body.Len() > 0 {
		method = "POST"
	}
	req, err := http.NewRequest(method, Server+"/api/v1/"+path, body)
	must(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-OIT-Ledger", c.ledger)
	req.Header.Set("X-OIT-Client", "service")
	if path == "_agent/revoke" {
		req.Header.Set("X-OIT-Agent-Key", CallerKey)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("%s: HTTP %d", path, resp.StatusCode)
	}
	must(t, json.NewDecoder(resp.Body).Decode(out))
}

func LoginAs(t *testing.T, ledger, operator string) acceptanceClient {
	t.Helper()
	c := acceptanceClient{t: t, ledger: ledger}
	var body bytes.Buffer
	must(t, json.NewEncoder(&body).Encode(map[string]string{"operator": operator, "password": "abc123"}))
	var login struct{ Token, CSRFToken string }
	c.call("_session/signin", &body, &login)
	c.Token, c.CSRF = login.Token, login.CSRFToken
	var who struct{ Ledger, Operator string }
	c.call("_session", &bytes.Buffer{}, &who)
	if who.Ledger != ledger || who.Operator != operator {
		t.Fatal("unexpected operator")
	}
	return c
}

// ReceiptAmount checks the independent operator API against the synthetic ledger.
func ReceiptAmount(t *testing.T, ledger string, db *pgxpool.Pool) string {
	t.Helper()
	c := LoginAs(t, ledger, "worker")
	var receipt struct{ NativeAmount string }
	c.call("sup/v_ab/by-number/AB-1", &bytes.Buffer{}, &receipt)
	var stored string
	must(t, db.QueryRow(context.Background(), "SELECT amount::text FROM isolated.ebs_vr WHERE voucher_id=1").Scan(&stored))
	if receipt.NativeAmount != stored {
		t.Fatal("API and ledger disagree")
	}
	return stored
}

// RevokeAtIssuer leaves the platform's cached binding untouched.
func RevokeAtIssuer(t *testing.T, ledger, agent, operator string) {
	var body bytes.Buffer
	must(t, json.NewEncoder(&body).Encode(map[string]string{"agent": agent, "operator": operator}))
	c := acceptanceClient{t: t, ledger: ledger}
	var reply struct{ State string }
	c.call("_agent/revoke", &body, &reply)
	if reply.State != "revoked" {
		t.Fatal("issuer revoke failed")
	}
}

// The trusted sign-in adapter alone sees the browser envelope and response header.
func BrowserLogin(t *testing.T, model, ledger, operator string) map[string]any {
	t.Helper()
	body, err := json.Marshal(map[string]string{"ledgerId": ledger, "identifier": operator, "password": "abc123"})
	must(t, err)
	req, err := http.NewRequest("POST", Server+"/api/v1/_session/signin", bytes.NewReader(body))
	must(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-OIT-Ledger", ledger)
	req.Header.Set("X-OIT-Model-Version", model)
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("browser login HTTP %d", res.StatusCode)
	}
	var envelope map[string]any
	must(t, json.NewDecoder(res.Body).Decode(&envelope))
	envelope["model"] = res.Header.Get("X-OIT-Model-Version")
	return envelope
}
