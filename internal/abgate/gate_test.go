package abgate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/hansonyu183/zagent/internal/oit"
)

// Exercise the transport only. The live authorization cases use oit-go.
func TestOneShot(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "ab.sock")
	t.Setenv("ZAGENT_AB_SOCKET", path)
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var old reply
	for _, tc := range []string{"first", "replay", "phase", "instance", "plan", "batch", "attempt", "unknown", "empty"} {
		done := make(chan error, 1)
		go func() {
			conn, err := l.Accept()
			if err != nil {
				done <- err
				return
			}
			defer conn.Close()
			var q request
			if err = json.NewDecoder(conn).Decode(&q); err != nil {
				done <- err
				return
			}
			r := reply{q, oit.ABAllow}
			switch tc {
			case "first":
				old = r
			case "replay":
				r = old
			case "phase":
				r.Request.Phase = "release"
			case "instance":
				r.Request.Instance = "other"
			case "plan":
				r.Request.Plan = "other"
			case "batch":
				r.Request.ID++
			case "attempt":
				r.Request.Attempt++
			case "unknown":
				r.Decision = oit.ABUnverified
			case "empty":
				r.Decision = ""
			}
			done <- json.NewEncoder(conn).Encode(r)
		}()
		got := Allow(context.Background(), "restore", "snapshot", "claim", Batch{"a", "p", "event", 3, 2})
		if err := <-done; err != nil || got != (tc == "first") {
			t.Fatal(tc, got, err)
		}
	}
}
