package rpc

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestProbe(t *testing.T) {
	phase := os.Getenv("ZA49_PROBE")
	if phase == "" {
		t.Skip("run tests.rpc.probe")
	}
	socket, id, digest := os.Getenv("ZAGENT_SOCKET"), os.Getenv("ZA49_TARGET"), os.Getenv("ZA49_DIGEST")
	ctx := context.Background()
	running, ready, err := Probe(ctx, socket, "alice", id, digest)
	if err != nil || running != (phase != "cold") || ready != (phase == "ready") {
		t.Fatalf("%s: running=%t ready=%t err=%v", phase, running, ready, err)
	}
	if phase == "cold" {
		if _, _, err := Probe(ctx, socket, "alice", "different", digest); err == nil {
			t.Fatal("wrong target accepted as cold")
		}
	}
	if phase == "ready" {
		if running, ready, err := Probe(ctx, socket, "alice", id, strings.Repeat("0", 64)); err != nil || !running || ready {
			t.Fatal("wrong digest not reported as running but unavailable")
		}
	}
}
