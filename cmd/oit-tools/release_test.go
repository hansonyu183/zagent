package main

import (
	"context"
	"os"
	"os/exec"
	"testing"
)

func TestContractSync(t *testing.T) {
	if os.Getenv("OIT_RELEASE_REPO") == "" {
		t.Skip("run tests/oit/identity.sh contracts")
	}
	ctx := context.Background()
	var h host
	if err := h.sync(ctx); err != nil {
		t.Fatal(err)
	}
	original := h.release
	for _, n := range []string{"", "..", " AB-1", "AB\n1", "123456789012345678901"} {
		if h.validNumber(n) {
			t.Fatal("invalid AB number accepted")
		}
	}
	// Only mutate a disposable repository. Keep the same tool host alive.
	repo := t.TempDir()
	invalid := []string{"bad-digest", "bad-version", "duplicate", "ambiguous", "unmapped", "extra-tool", "lost-overlap", "online-scope", "scope", "wrong-action", "response", "optional-amount", "parameter", "method", "browser-model"}
	if original.Payables.Tool != "" {
		invalid = append(invalid, "ambiguous-payable", "wrong-init")
	}
	if len(original.Purchase) > 0 {
		invalid = append(invalid, "missing-aa")
	}
	if len(original.Reads) > 0 {
		invalid = append(invalid, "wrong-read")
	}
	fixture := exec.Command("python3", append([]string{"-I", "../../tests/oit/releases.py", repo}, invalid...)...)
	if out, err := fixture.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	t.Setenv("OIT_RELEASE_REPO", repo)
	selectVersion := func(tag string) {
		t.Helper()
		if err := exec.Command("git", "-C", repo, "checkout", "-q", "--detach", tag).Run(); err != nil {
			t.Fatal(err)
		}
	}
	selectVersion("compatible")
	if err := h.sync(ctx); err != nil || h.Version == original.Version || h.Tool != original.Tool {
		t.Fatal("compatible change not loaded", err)
	}
	for _, tag := range invalid {
		t.Run(tag, func(t *testing.T) {
			selectVersion(tag)
			for _, q := range []string{`{"action":"catalog","module":"sup","ledger":"west"}`, `{"action":"call","module":"sup","ledger":"west","tool":"sup.v_ab.by-number","number":"AB-1"}`} {
				if got := h.dispatch(ctx, []byte(q), nil); got.State != "unavailable" || len(got.Tools)+len(got.Rows) != 0 {
					t.Fatal("stale release used")
				}
			}
		})
	}
	selectVersion("restored")
	if err := h.sync(ctx); err != nil || h.Version != original.Version || h.Revision == original.Revision {
		t.Fatal("restored contract not loaded", err)
	}
}
