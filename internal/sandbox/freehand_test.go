package sandbox_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestFreehand(t *testing.T) {
	if os.Getenv("ZAGENT_FREEHAND") != "1" {
		t.Skip("set ZAGENT_FREEHAND=1 with the C1 image")
	}
	docker, call, _ := dockerHost(t, "zagent-test:36")
	prefix := fmt.Sprintf("c1%d", time.Now().UnixNano())
	agents := []string{prefix + "a", prefix + "b"}
	ids := map[string]string{}
	for _, a := range agents {
		call("POST", a, `{"cpus":1,"memoryMiB":384}`, 201)
		id := docker("inspect", "-f", "{{.Id}}", "zagent-"+a)
		t.Cleanup(func() { docker("rm", "-fv", id) })
		ids[a] = id
		call("POST", a+"/start", "", 204)
		t.Log(docker("exec", id, "python", "/probe.py", "freehand", a, "start"))
	}
	for i, a := range agents {
		id := ids[a]
		before := docker("inspect", "-f", "{{.State.StartedAt}}", id)
		call("POST", a+"/restart", "", 204)
		after := docker("inspect", "-f", "{{.State.StartedAt}}", id)
		logs := call("GET", a+"/logs", "", 200)
		if before == after || !strings.Contains(logs, after) || strings.Contains(logs, "receipt-") {
			t.Fatal("restart log mismatch")
		}
		docker("exec", id, "sh", "-ec", `test ! -e "calls-$1"`, "sh", agents[1-i])
		t.Log(docker("exec", id, "python", "/probe.py", "freehand", a, "resume"))
		var state struct {
			ID                      string
			CPUUsageNS, MemoryBytes int64
		}
		if json.Unmarshal([]byte(call("GET", a, "", 200)), &state) != nil || state.ID != id || state.CPUUsageNS <= 0 || state.MemoryBytes <= 0 {
			t.Fatal("resource readback mismatch")
		}
		if docker("exec", id, "cat", "calls-"+a) != "/workspace" {
			t.Fatal("tool readback mismatch")
		}
		t.Logf("%c cpu_ns=%d memory=%d", 'A'+i, state.CPUUsageNS, state.MemoryBytes)
	}
}
