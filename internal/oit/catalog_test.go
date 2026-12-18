package oit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

func browserModel(t *testing.T) string {
	t.Helper()
	raw, err := exec.Command(os.Getenv("ZA39_BIN")+"/oit-tools", "-contracts").Output()
	must(t, err)
	var contract struct{ Model string }
	must(t, json.Unmarshal(raw, &contract))
	return contract.Model
}

// Probe the real router with an empty body. The #39 ledgers have no browser
// write services. A 503 after authentication is not a successful operation.
func TestBrowserGuards(t *testing.T) {
	if os.Getenv("ZA39_DATABASE") == "" {
		t.Skip("run tests/oit/identity.sh")
	}
	login := oittest.LoginAs(t, "east", "worker")
	model := browserModel(t)
	for _, step := range []struct {
		name, ledger, version, csrf string
		status                      int
	}{
		{"wrong model", "east", "stale", "", 409},
		{"other ledger", "west", model, login.CSRF, 401},
		{"missing csrf", "east", model, "", 403},
		{"wrong csrf", "east", model, "wrong", 403},
		{"disabled operation", "east", model, login.CSRF, 503},
	} {
		t.Run(step.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, oittest.Server+"/api/v1/sup/v_ab", nil)
			must(t, err)
			req.Header.Set("X-OIT-Model-Version", step.version)
			req.Header.Set("X-OIT-Ledger", step.ledger)
			req.Header.Set("Authorization", "Bearer "+login.Token)
			req.Header.Set("X-CSRF-Token", step.csrf)
			res, err := http.DefaultClient.Do(req)
			must(t, err)
			defer res.Body.Close()
			if res.StatusCode != step.status || res.Header.Get("X-OIT-Model-Version") != model {
				t.Fatalf("unexpected response: %d", res.StatusCode)
			}
		})
	}
}

type toolReply struct {
	State string    `json:"state"`
	Tools []string  `json:"tools,omitempty"`
	Rows  []Receipt `json:"rows,omitempty"`
}

func toolEnv() []string {
	return append(os.Environ(), "PGDATABASE="+os.Getenv("ZA39_DATABASE"), "OIT_URL="+oittest.Server)
}

func startManagement(t *testing.T) func() {
	stop, _, _ := managementProcess(t)
	return stop
}

func managementProcess(t *testing.T, env ...string) (func(), string, string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	address := listener.Addr().String()
	_, port, err := net.SplitHostPort(address)
	must(t, err)
	listener.Close()
	management := exec.Command(os.Getenv("ZA39_BIN") + "/zagent")
	password := hex.EncodeToString(randomKey(t))
	management.Env = append(append(toolEnv(), env...), "ZAGENT_PASSWORD="+password, "ZAGENT_PORT="+port)
	must(t, management.Start())
	stop := func() {
		if management.ProcessState == nil {
			must(t, management.Process.Signal(os.Interrupt))
			management.Wait()
		}
	}
	t.Cleanup(stop)
	for n := 0; ; n++ {
		res, err := http.Get("http://" + address + "/status")
		if err == nil {
			res.Body.Close()
			if res.StatusCode != 401 {
				t.Fatalf("management status %d", res.StatusCode)
			}
			break
		}
		if n == 100 {
			t.Fatal("management unavailable")
		}
		time.Sleep(50 * time.Millisecond)
	}
	return func() {
		stop()
		if conn, err := net.DialTimeout("tcp", address, time.Second); err == nil {
			conn.Close()
			t.Fatal("management still reachable")
		}
	}, port, password
}

func toolCommand(t *testing.T, db *pgxpool.Pool, key []byte, args ...string) (*exec.Cmd, func()) {
	t.Helper()
	dir := os.Getenv("ZA39_BIN")
	stop := startManagement(t)
	_, err := db.Exec(context.Background(), `INSERT INTO gov_agents(id,department,enabled) VALUES('buyer','test',true);
 INSERT INTO gov_templates VALUES('reader','{"tool:oit":"allow"}');
 INSERT INTO gov_assignments VALUES('agent:buyer','reader')`)
	must(t, err)
	cmd := exec.Command(dir+"/oit-tools", args...)
	cmd.Env = append(toolEnv(), "OIT_DELEGATION_KEY="+oittest.CallerKey, "ZAGENT_OIT_SEAL_KEY="+hex.EncodeToString(key))
	return cmd, stop
}

func toolProcesses(t *testing.T, db *pgxpool.Pool, key []byte) (func(any) toolReply, func()) {
	cmd, stop := toolCommand(t, db, key, "buyer")
	return toolStream[toolReply](t, cmd), stop
}

func toolStream[T any](t *testing.T, cmd *exec.Cmd) func(any) T {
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

// Use the same running client across shutdown, permission changes and expiry.
func startTools(t *testing.T, db *pgxpool.Pool, key []byte) func(string, string, string) {
	request, stop := toolProcesses(t, db, key)
	probe := func(ledger, action, state string) {
		t.Helper()
		q := map[string]string{"module": "sup", "ledger": ledger, "action": action}
		switch action {
		case "spoof":
			q["action"] = "catalog"
			q["agent"] = "other"
		case "catalog":
		default:
			q["action"] = "call"
			q["tool"] = action
			if action == "call" {
				q["tool"] = "sup.v_ab.by-number"
			}
			q["number"] = "AB-1"
		}
		r := request(q)
		if r.State != state {
			t.Fatalf("%s %s: got %q, want %q", ledger, action, r.State, state)
		}
		if state != "ok" {
			if len(r.Tools)+len(r.Rows) != 0 {
				t.Fatal("unauthorized result")
			}
		} else if action == "catalog" {
			if len(r.Tools) != 1 || r.Tools[0] != "sup.v_ab.by-number" {
				t.Fatal("catalog mismatch")
			}
		} else {
			if len(r.Rows) != 1 {
				t.Fatal("unexpected row count")
			}
			verifyReceipt(t, r.Rows[0], ledger, database(t, "_"+ledger))
		}
	}
	probe("east", "spoof", "invalid")
	for _, op := range []string{"script", "sup.v_ab.numbering", "sup.v_ab.posting", "service.identity", "browser.sup.v_ab.by-number"} {
		probe("east", op, "invalid")
	}
	probe("east", "catalog", "ok")
	probe("east", "call", "ok")
	stop()
	return probe
}

func randomKey(t *testing.T) []byte {
	p := make([]byte, 32)
	_, err := rand.Read(p)
	must(t, err)
	return p
}
