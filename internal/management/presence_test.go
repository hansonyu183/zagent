package management

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
)

func TestPresenceVector(t *testing.T) {
	path := os.Getenv("OIT_PRESENCE_VECTOR")
	if path == "" {
		t.Skip("see docs/management.md")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		PublicKey, Ledger, Operator, Status, Wake, WrongAudience, ExtraTarget string
		Now                                                                   int64
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	want := oit.Identity{Ledger: v.Ledger, Operator: v.Operator}
	for action, proof := range map[string]string{"status": v.Status, "wake": v.Wake} {
		if id, err := verifyPresence(v.PublicKey, action, proof, v.Now); err != nil || id != want {
			t.Fatalf("%s: %v", action, err)
		}
	}
	for _, bad := range []struct {
		action, proof string
		now           int64
	}{
		{"status", v.Wake, v.Now}, {"wake", v.Status, v.Now}, {"wake", v.WrongAudience, v.Now}, {"wake", v.ExtraTarget, v.Now},
		{"status", v.Status, v.Now + 60}, {"wake", v.Wake + "x", v.Now},
	} {
		if id, err := verifyPresence(v.PublicKey, bad.action, bad.proof, bad.now); err == nil || id != (oit.Identity{}) {
			t.Fatal("invalid presence accepted")
		}
	}
}

func TestPresenceResult(t *testing.T) {
	ready := sandbox.FreehandState{Running: true, AdapterReady: true}
	for _, tt := range []struct {
		state sandbox.FreehandState
		err   error
		want  string
	}{
		{sandbox.FreehandState{}, nil, "sleeping"},
		{sandbox.FreehandState{Running: true}, nil, "pending"},
		{ready, nil, "probe"},
		{ready, governance.Forbidden, "denied"},
		{ready, governance.Conflict, ""},
	} {
		if got := presenceResult(tt.state, tt.err); got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}
