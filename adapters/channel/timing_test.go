package channel

import (
	"context"
	"testing"
	"time"
)

func TestFirstArrivals(t *testing.T) {
	s := Begin("one")
	s.start = s.start.Add(-3 * time.Second)
	observe := func(state string, content bool) bool { return s.Receive("one", "m", "c", state, content) }
	for _, state := range []string{"", "unknown", "failed", "waiting_confirmation", "running", "completed", "reply"} {
		if observe(state, false) {
			t.Fatal(state)
		}
	}
	if s.Receive("two", "m", "c", "accepted", false) || s.Receive("one", "n", "c", "accepted", false) || s.Receive("one", "m", "d", "accepted", false) || s.Times() != (Times{}) {
		t.Fatal("wrong request or spurious feedback")
	}
	if !observe("accepted", false) || !observe("running", true) || !observe("reply", true) || !observe("completed", true) {
		t.Fatal("missing first event")
	}
	got := s.Times()
	if got.Accepted < 3*time.Second || got.Progress < got.Accepted || got.FirstReply < got.Progress || got.Completed < got.FirstReply {
		t.Fatal(got)
	}
	for _, state := range []string{"accepted", "running", "reply", "completed"} {
		if observe(state, true) || s.Times() != got {
			t.Fatal("replaced first event")
		}
	}
}

func TestUnconfirmed(t *testing.T) {
	manage := Manage(t.TempDir()+"/missing", "/private/socket", 0, 1, 2)
	if state, err := manage(context.Background(), "status", "proof"); state != 0 || err != ErrUnconfirmed {
		t.Fatal(state, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if state, err := manage(ctx, "wake", "proof"); state != 0 || err != context.Canceled {
		t.Fatal(state, err)
	}
}
