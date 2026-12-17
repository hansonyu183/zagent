package livepurchase

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

// Start both sides from scratch without sharing a terminal or any pending
// requests. Only the original login and durable evidence survive the handoff.
func verifyPurchase(t *testing.T, ctx context.Context, dir string, env []string, original any, want string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	tool, client := socketPair(t)
	service := exec.CommandContext(ctx, filepath.Join(dir, "oit-tools"), "-confirm-current")
	service.Stdin, service.Stdout, service.Stderr = tool, tool, os.Stderr
	service.Env = append(env, "ZAGENT_CONFIRM_CURRENT_SOCKET="+filepath.Join(dir, "check-"+want))
	must(service.Start())
	tool.Close()
	defer func() { client.Close(); must(service.Wait()) }()
	raw, err := json.Marshal(original)
	must(err)
	run := exec.CommandContext(ctx, filepath.Join(dir, "oit-purchase"), "-verify")
	run.ExtraFiles = []*os.File{nil, client}
	run.Stdin = bytes.NewReader(raw)
	run.Env = []string{"ZAGENT_PURCHASE_EXECUTION=" + filepath.Join(dir, "execution")}
	data, err := run.Output()
	must(err)
	if string(data) != "{\"state\":\""+want+"\"}\n" {
		t.Fatal("unexpected recovery response")
	}
	t.Log("fresh purchase host, no terminal", want)
}

func socketPair(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range pair {
		syscall.CloseOnExec(fd)
	}
	return os.NewFile(uintptr(pair[0]), "server"), os.NewFile(uintptr(pair[1]), "client")
}
