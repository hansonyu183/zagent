package collabfixture

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/collaboration"
)

// The private key, online session and password stay inside the #263 fixture.
func Signer(t *testing.T) (ed25519.PublicKey, func(collaboration.Intent) string) {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	dir := os.Getenv("ZA39_BIN")
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "signer"), "-config", filepath.Join(dir, "config"))
	for _, k := range []string{"PGHOST", "PGPORT", "PGUSER", "PGPASSWORD", "ZA57_MODE"} {
		cmd.Env = append(cmd.Env, k+"="+os.Getenv(k))
	}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	check(err)
	out, err := cmd.StdoutPipe()
	check(err)
	check(cmd.Start())
	t.Cleanup(func() {
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	})
	enc, dec := json.NewEncoder(in), json.NewDecoder(out)
	// Pin before sending any request. Never accept a key paired with a proof.
	var key ed25519.PublicKey
	check(dec.Decode(&key))
	return key, func(i collaboration.Intent) string {
		t.Helper()
		check(enc.Encode(struct {
			RequestID, Action string
			Shown             collaboration.Request
		}{i.RequestID, i.Action, i.Shown}))
		var proof string
		check(dec.Decode(&proof))
		return proof
	}
}
