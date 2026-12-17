package sandbox_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/sandbox"
)

func dockerHost(t *testing.T, image string) (func(...string) string, func(string, string, string, int) string, func()) {
	socket := os.Getenv("ZAGENT_SOCKET")
	if socket == "" {
		t.Skip("set ZAGENT_SOCKET for real Docker acceptance")
	}
	docker := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("docker", append([]string{"-H", "unix://" + socket}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v", args[0], err)
		}
		return strings.TrimSpace(string(out))
	}
	newHost := func() *httptest.Server {
		return httptest.NewServer(sandbox.New(socket, image, func(r *http.Request) bool {
			return r.Header.Get("Authorization") == "Bearer test-admin"
		}))
	}
	host := newHost()
	t.Cleanup(func() { host.Close() })
	call := func(method, path, body string, want int) string {
		t.Helper()
		req, err := http.NewRequest(method, host.URL+"/sandboxes/"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer test-admin")
		res, err := host.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s %s got %d want %d", method, path, res.StatusCode, want)
		}
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	return docker, call, func() { host.Close(); host = newHost() }
}

func TestDocker(t *testing.T) {
	docker, call, restartHost := dockerHost(t, "zagent-test:34")
	prefix := fmt.Sprintf("test%d", time.Now().UnixNano())
	foreign := docker("create", "--name", "zagent-"+prefix, "zagent-test:34")
	t.Cleanup(func() { docker("rm", "-f", foreign) })
	call("POST", prefix+"/start", "", 409)
	if docker("inspect", "-f", "{{.State.Status}}", foreign) != "created" {
		t.Fatal("foreign container changed")
	}
	call("POST", prefix+"x", `{"cpus":1,"memoryMiB":64,"Privileged":true}`, 400)
	agents := []string{prefix + "a", prefix + "b"}
	ids := map[string]string{}
	for i, a := range agents {
		limits := fmt.Sprintf(`{"cpus":1,"memoryMiB":%d}`, 128+i*64)
		call("POST", a, limits, 201)
		id := docker("inspect", "-f", "{{.Id}}", "zagent-"+a)
		t.Cleanup(func() { docker("rm", "-fv", id) })
		ids[a] = id
		if docker("inspect", "-f", `{{range .Mounts}}{{.Type}}:{{.Destination}}{{end}}`, id) != "volume:/workspace" {
			t.Fatal("missing private workspace volume")
		}
		call("POST", a, limits, 409)
		call("PUT", a, fmt.Sprintf(`{"cpus":1,"memoryMiB":%d}`, 192+i*64), 204)
		call("POST", a+"/start", "", 204)
		var state struct {
			ID, Status                         string
			MemoryBytes, CPUUsageNS, MemoryMiB int64
		}
		if err := json.Unmarshal([]byte(call("GET", a, "", 200)), &state); err != nil {
			t.Fatal(err)
		}
		actual := docker("inspect", "-f", "{{.State.Status}} {{.HostConfig.Memory}} {{.HostConfig.NetworkMode}}", id)
		t.Logf("%c %s cpu_ns=%d memory=%d", 'A'+i, actual, state.CPUUsageNS, state.MemoryBytes)
		if state.ID != id || state.Status != "running" || state.MemoryBytes <= 0 || state.CPUUsageNS <= 0 || state.MemoryMiB != int64(192+i*64) || actual != fmt.Sprintf("running %d none", (192+i*64)<<20) {
			t.Fatal("state mismatch")
		}
	}
	for _, a := range agents {
		id := ids[a]
		docker("cp", os.Getenv("ZAGENT_APK"), id+":/tmp/tree.apk")
		docker("exec", id, "sh", "-ec", `echo "$1" > "$1"; echo "$1" > /etc/agent.conf; apk add --no-network /tmp/tree.apk; rm /tmp/tree.apk`, "sh", a)
		call("POST", a+"/stop", "", 204)
		if docker("inspect", "-f", "{{.State.Status}}", id) != "exited" {
			t.Fatal("not stopped")
		}
		restartHost()
		call("POST", a+"/start", "", 204)
		call("POST", a+"/restart", "", 204)
		docker("exec", id, "sh", "-ec", `test "$(cat "$1")" = "$1"; test "$(cat /etc/agent.conf)" = "$1"; tree --version`, "sh", a)
	}
	for i, a := range agents {
		port := fmt.Sprint(8080 + i)
		docker("exec", "-d", ids[a], "nc", "-lk", "-p", port, "-e", "cat")
		docker("exec", ids[a], "nc", "-zw2", "127.0.0.1", port)
	}
	for i, a := range agents {
		peer := agents[1-i]
		docker("exec", ids[a], "sh", "-ec", `test ! -e "$1"; test ! -S /var/run/docker.sock
 ps > /tmp/list
 grep -q "^ *[0-9]* .* nc -lk -p $2" /tmp/list
 if grep -q "nc -lk -p $3" /tmp/list; then exit 1; fi
 for host in 127.0.0.1 "zagent-$1"; do if timeout 1 nc -zw2 "$host" "$3"; then exit 1; fi; done`, "sh", peer, fmt.Sprint(8080+i), fmt.Sprint(8081-i))
	}
	t.Log("both restored; file/process/TCP cross checks denied")
	a, b := agents[0], agents[1]
	started := docker("inspect", "-f", "{{.State.StartedAt}}", ids[b])
	docker("exec", ids[a], "touch", "fail")
	call("POST", a+"/restart", "", 204)
	if docker("wait", ids[a]) != "42" || !strings.Contains(docker("logs", ids[a]), "synthetic-secret") {
		t.Fatal("failure injection")
	}
	state := call("GET", a, "", 200)
	// Engine events may lag inspect, particularly across a VM clock boundary.
	deadline := time.Now().Add(5 * time.Second)
events:
	for {
		logs := call("GET", a+"/logs", "", 200)
		var log struct {
			ExitCode  int
			StartedAt time.Time
			Events    []struct {
				Action   string
				TimeNano int64
			}
		}
		if err := json.Unmarshal([]byte(logs), &log); err != nil {
			t.Fatal(err)
		}
		if log.StartedAt.IsZero() || log.ExitCode != 42 || strings.Contains(logs+state, "synthetic-secret") {
			t.Fatal("missing or unsafe diagnostics")
		}
		for _, e := range log.Events {
			if e.Action == "die" && e.TimeNano >= log.StartedAt.UnixNano() {
				break events
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("missing die event for failed start")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(state, `"status":"exited"`) || !strings.Contains(state, `"exitCode":42`) || !strings.Contains(state, `"memoryBytes":0`) {
		t.Fatal("unexpected failure state")
	}
	if !strings.Contains(call("GET", b, "", 200), `"status":"running"`) || docker("inspect", "-f", "{{.State.StartedAt}}", ids[b]) != started {
		t.Fatal("peer restarted")
	}
	docker("exec", ids[b], "nc", "-zw2", "127.0.0.1", "8081")
	t.Log("A exited 42; sanitized logs; B still serving")
}
