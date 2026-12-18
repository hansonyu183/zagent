// Compiled only in the temporary #55 integration tree.
package oit

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

func platformRestart(t *testing.T) func() {
	cmd := exec.Command("python3", "-B", "../../tests/scheduler/confirmation.py")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	must(t, err)
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	t.Cleanup(func() {
		fmt.Fprintln(in, "finished")
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	})
	decoder := json.NewDecoder(out)
	var ready string
	must(t, decoder.Decode(&ready))
	if ready != "ready" {
		t.Fatal("platform not ready")
	}
	return func() {
		_, err := fmt.Fprintln(in, "restart")
		must(t, err)
		var result json.RawMessage
		must(t, decoder.Decode(&result))
		t.Logf("scheduler probe %s", result)
	}
}

func checkABRestart(t *testing.T, f abFixture, key, id string) {
	withheld := func() {
		if f.run("", "-deliver", f.binding.Agent, key) != `{"state":"unavailable"}` || f.waiting(key) != id {
			t.Fatal("unapproved AB result released or original wait changed")
		}
	}
	withheld()
	trigger := time.Now()
	f.stop() // In this integration the stop hook restarts both services.
	if f.run("", "-resume", f.binding.Agent, key) != `{"state":"confirm"}` {
		t.Fatal("manager failed to reconcile the original operation")
	}
	withheld()
	elapsed := time.Since(trigger)
	t.Logf("same execution and confirmation waiting, no disclosure; restored in %v", elapsed)
	if elapsed > 2*time.Minute {
		t.Fatal("operation confirmation restart exceeded 120s")
	}
}
