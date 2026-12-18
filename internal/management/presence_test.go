package management

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/principal"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/internal/signedproof"
)

func TestPresenceVector(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := base64.RawURLEncoding.EncodeToString(pub)
	claims := map[string]any{"aud": "zagent.management.channel-presence.v1", "purpose": "status", "channel": "chat", "subject": "alice", "iat": 100, "exp": 160}
	for _, extra := range []bool{false, true} {
		if extra {
			claims["agent"] = "bob"
		}
		proof, err := signedproof.Sign(priv, claims)
		if err != nil {
			t.Fatal(err)
		}
		id, err := verifyPresence(key, "status", proof, 115)
		if extra {
			if err == nil {
				t.Fatal("accepted extra target")
			}
			continue
		}
		if err != nil || id != (principal.Identity{Channel: "chat", Subject: "alice"}) {
			t.Fatal(err)
		}
		if _, err = verifyPresence(key, "wake", proof, 115); err == nil {
			t.Fatal("wrong purpose")
		}
		if _, err = verifyPresence(key, "status", proof, 160); err == nil {
			t.Fatal("expired")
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
