package oit

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"github.com/hansonyu183/zagent/tests/oit"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func runHistory(t *testing.T, binary, test, database string, extra ...string) {
	t.Helper()
	cmd := exec.Command(os.Getenv("ZA39_BIN")+"/"+binary, "-test.run=^"+test+"$", "-test.v")
	for _, k := range []string{"PATH", "PGHOST", "PGPORT", "PGUSER", "PGPASSWORD", "TMPDIR"} {
		cmd.Env = append(cmd.Env, k+"="+os.Getenv(k))
	}
	cmd.Env = append(cmd.Env, "PGDATABASE="+database)
	cmd.Env = append(cmd.Env, extra...)
	data, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(data), "--- PASS: "+test+" ") {
		t.Fatalf("%s: %v %s", test, err, data)
	}
}
func captureAB(t *testing.T) string {
	dir := t.TempDir()
	runHistory(t, "history", "TestABHistory", os.Getenv("ZA39_DATABASE"), "ZA52_DIR="+dir)
	return dir
}
func rollbackAB(t *testing.T, state, dir, key, id string) {
	src := os.Getenv("ZA39_DATABASE")
	target := "za_restore_" + src + "_" + state
	runHistory(t, "history", "TestABHistory", src, "ZA52_DIR="+dir, "ZA52_TARGET="+target)
	t.Cleanup(func() { must(t, exec.Command("dropdb", target).Run()) })
	t.Setenv("ZA39_DATABASE", target)
	socket := os.Getenv("ZA39_BIN") + "/" + state + ".sock"
	t.Setenv("ZAGENT_CONFIRM_SOCKET", socket)
	ctx := context.Background()
	db := toolDB(t)
	seal := randomKey(t)
	s, err := NewToolService(ctx, db, oittest.Server, seal, oittest.CallerKey)
	must(t, err)
	b := bindBuyer(t, ctx, s)
	startManagement(t)
	runHistory(t, "decision", "TestOldConfirmation", target, "ZAGENT_CONFIRM_SOCKET="+socket, "ZA52_KEY="+key, "ZA52_ID="+id)
	run := func(input string, args ...string) string {
		cmd := exec.Command(os.Getenv("ZA39_BIN")+"/oit-tools", args...)
		cmd.Env = append(toolEnv(), "OIT_DELEGATION_KEY="+oittest.CallerKey, "ZAGENT_OIT_SEAL_KEY="+hex.EncodeToString(seal))
		cmd.Stdin = strings.NewReader(input)
		raw, err := cmd.Output()
		must(t, err)
		return strings.TrimSpace(string(raw))
	}
	for _, action := range []string{"-resume", "-deliver"} {
		if run("", action, b.Agent, key) != `{"state":"unavailable"}` {
			t.Fatal("old request recovered")
		}
	}
	must(t, db.QueryRow(ctx, `SELECT 1 WHERE NOT EXISTS(SELECT FROM management_confirmations) AND NOT EXISTS(SELECT FROM oit_ab_requests)`).Scan(nil))
	var fresh struct{ State, Key string }
	must(t, json.Unmarshal([]byte(run(callAB, "-begin", b.Agent)), &fresh))
	if fresh.State != "confirm" || fresh.Key == "" || fresh.Key == key {
		t.Fatal("same input did not require a fresh confirmation")
	}
	must(t, db.QueryRow(ctx, `SELECT 1 FROM management_confirmations WHERE request_key=$1 AND id<>$2 AND state='waiting' AND decided_at IS NULL AND consumed_at IS NULL`, fresh.Key, id).Scan(nil))
	t.Log(state, "snapshot isolated; rebound, old ID conflicted, old key unavailable; identical request waiting under new IDs")
}
