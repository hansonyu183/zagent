package oit

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// This test needs #67's adapter, but makes no employee decision.
func TestFreehandHandoff(t *testing.T) {
	id := os.Getenv("ZA43_FREEHAND")
	if id == "" || os.Getenv("ZA43_HANDOFF") != "1" {
		t.Skip("run identity.sh handoff with #67")
	}
	f := newABFixture(t, toolDB(t))
	fd, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	must(t, err)
	parent, child := os.NewFile(uintptr(fd[0]), "host"), os.NewFile(uintptr(fd[1]), "tool")
	link, err := net.FileConn(parent)
	parent.Close()
	must(t, err)
	defer link.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("ZA39_BIN")+"/oit-tools", "-freehand-handoff", f.binding.Agent)
	cmd.Env = append(f.env, "ZAGENT_SOCKET="+os.Getenv("ZA43_SOCKET"))
	cmd.ExtraFiles = []*os.File{child}
	err = cmd.Start()
	child.Close()
	must(t, err)
	defer func() { exec.Command("docker", "stop", "-t", "1", id).Run(); cmd.Wait() }()
	recv, send := json.NewDecoder(link), json.NewEncoder(link)
	recv.DisallowUnknownFields()
	var prior string
	for _, action := range []string{"pause", "stale", "deliver"} {
		mode := "online"
		if prior == "" {
			mode = "first"
		}
		run := exec.CommandContext(ctx, "python3", "-B", "-m", "tests.oit.freehand", id, mode)
		run.Dir = "../.."
		run.Stdin = strings.NewReader(callAB)
		run.Stderr = os.Stderr
		var result bytes.Buffer
		run.Stdout = &result
		must(t, run.Start())
		must(t, link.SetDeadline(time.Now().Add(18*time.Second)))
		var event struct{ State, Key string }
		must(t, recv.Decode(&event))
		if event.State != "confirm" || event.Key == "" || event.Key == prior {
			t.Fatal("missing distinct original key")
		}
		idBefore := f.waiting(event.Key)
		key, want := event.Key, "unavailable"
		if action == "pause" {
			want = "confirm"
		} else if action == "stale" {
			key, action = prior, "deliver"
		}
		must(t, send.Encode(map[string]string{"action": action, "key": key}))
		must(t, run.Wait())
		if strings.TrimSpace(result.String()) != `{"code":503,"data":{"state":"`+want+`"}}` {
			t.Fatal("unexpected sandbox response")
		}
		if f.run("", "-resume", f.binding.Agent, event.Key) != `{"state":"confirm"}` || f.waiting(event.Key) != idBefore {
			t.Fatal("original wait changed")
		}
		prior = event.Key
	}
}
