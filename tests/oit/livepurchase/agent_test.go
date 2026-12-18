package livepurchase

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hansonyu183/zagent/internal/oit"
	oittest "github.com/hansonyu183/zagent/tests/oit"
)

func agentPurchase(t *testing.T, ctx context.Context, dir string, client *os.File, user string, login map[string]any, q oit.AACheck, want string) string {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	slot, err := os.MkdirTemp(dir, "original-")
	must(err)
	path := filepath.Join(slot, "execution")
	host := exec.CommandContext(ctx, filepath.Join(dir, "oit-tools"), "-freehand-online", user, "aa91", user)
	host.Env = append(os.Environ(), "OIT_URL="+oittest.Server, "ZAGENT_PURCHASE_EXECUTION="+path)
	host.ExtraFiles = []*os.File{client}
	host.Stderr = os.Stderr
	w, err := host.StdinPipe()
	must(err)
	r, err := host.StdoutPipe()
	must(err)
	must(host.Start())
	defer func() { w.Close(); must(host.Wait()) }()
	login["Context"] = map[string]any{"Purchase": q}
	must(json.NewEncoder(w).Encode(login))
	var signed struct{ State string }
	must(json.NewDecoder(r).Decode(&signed))
	if signed.State != "ok" {
		t.Fatal("agent login failed")
	}
	tool := "sup.v_ab." + q.Action
	mode := "first"
	turn := func(request string, code int) string {
		t.Helper()
		run := exec.CommandContext(ctx, "python3", "-B", "-m", "tests.oit.freehand", os.Getenv("ZA45_"+user), mode)
		modeCatalog := mode == "first"
		mode = "online"
		run.Stdin = bytes.NewBufferString(request)
		run.Stderr = os.Stderr
		payload, err := run.Output()
		must(err)
		var reply struct {
			Code int
			Data struct {
				State, Result string
				Tools         []string
			}
		}
		d := json.NewDecoder(bytes.NewReader(payload))
		d.DisallowUnknownFields()
		must(d.Decode(&reply))
		if reply.Code != code || code == 200 && reply.Data.State != "ok" || code == 400 && reply.Data.State != "invalid" {
			t.Fatalf("agent reply %d %s", reply.Code, reply.Data.State)
		}
		if modeCatalog && !slices.Contains(reply.Data.Tools, tool) {
			t.Fatal("missing original")
		}
		return reply.Data.Result
	}
	turn(`{"action":"catalog","module":"sup","ledger":"aa91"}`, 200)
	call := `{"action":"call","module":"sup","ledger":"aa91","tool":"` + tool + `"`
	if q.Action == "create-from-aa" {
		if turn(call+`,"arguments":{"quantity":"4"}}`, 400) != "" {
			t.Fatal("unexpected disclosure")
		}
	}
	call += "}"
	if turn(call, 200) != "pending" {
		t.Fatal("expected pending")
	}
	for range 4 {
		switch turn(call, 200) {
		case "pending":
			continue
		case want:
			key, err := os.ReadFile(path)
			must(err)
			return string(key)
		default:
			t.Fatal("unexpected agent outcome")
		}
	}
	t.Fatal("no result")
	return ""
}
