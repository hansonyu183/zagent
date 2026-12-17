package recovery

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestDurable(t *testing.T) {
	var in, out bytes.Buffer
	w := tar.NewWriter(&in)
	for _, name := range []string{"./memory/report", "./login", "./session", "./browser/cookies", "./tmp/token", "./.env.local", "./.aws/credentials"} {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := copyWorkspace(&in, &out, excluded); err != nil {
		t.Fatal(err)
	}
	r := tar.NewReader(&out)
	h, err := r.Next()
	if err != nil || h.Name != "memory/report" {
		t.Fatal(h, err)
	}
	if _, err = r.Next(); err != io.EOF {
		t.Fatal("transient data in archive")
	}
	var bad bytes.Buffer
	writer := tar.NewWriter(&bad)
	if err := writer.WriteHeader(&tar.Header{Name: "../escape"}); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	if copyWorkspace(&bad, io.Discard, excluded) == nil {
		t.Fatal("unsafe tar path")
	}
}

func TestRetention(t *testing.T) {
	if os.Getenv("ZAGENT_RESTIC_TEST") != "1" {
		t.Skip("requires restic")
	}
	ctx := context.Background()
	root := t.TempDir()
	repo := Target{filepath.Join(root, "repo"), filepath.Join(root, "key")}
	assets := filepath.Join(root, "assets")
	if err := os.Mkdir(assets, 0700); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("openssl", "rand", "-hex", "-out", repo.PasswordFile, "32").Run(); err != nil {
		t.Fatal(err)
	}
	os.Chmod(repo.PasswordFile, 0600)
	config := filepath.Join(root, "config")
	save := func(dir string) {
		raw, _ := json.Marshal(map[string]any{"targets": []Target{repo}, "assets": dir})
		if err := os.WriteFile(config, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save(root)
	if _, err := Load(config, nil); err == nil {
		t.Fatal("backup may include key")
	}
	save(assets)
	s, err := Load(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.run(ctx, "", "init"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "data"), []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"daily", "manual", "archive", "handover"} {
		if _, err := repo.run(ctx, assets, "backup", ".", "--time", time.Now().AddDate(0, 0, -45).Format("2006-01-02 15:04:05"), "--host", "zagent", "--tag", tag); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := digest(assets)
	if err != nil {
		t.Fatal(err)
	}
	now, err := repo.save(ctx, assets, "daily", sum)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.expire(ctx, "daily", s.Schedule["daily"].Keep); err != nil {
		t.Fatal(err)
	}
	items, err := repo.list(ctx)
	if err != nil || len(items) != 4 {
		t.Fatal(len(items), err)
	}
	for _, item := range items {
		if item.Tags[0] == "daily" && item.ID != now.ID {
			t.Fatal("expired daily retained")
		}
	}
}

func TestWorkspaceOnly(t *testing.T) {
	const merged = "C /usr\nC /usr/sbin\nA /usr/sbin/docker-init\n"
	for _, changes := range []string{"", "A /workspace\n", "A /sbin/docker-init\nC /sbin\n", merged, "A /workspace\n" + merged} {
		if !workspaceOnly(changes) {
			t.Errorf("rejected %q", changes)
		}
	}
	for _, changes := range []string{
		"C /usr\n", "C /usr\nC /usr/sbin\n", "A /usr/sbin/docker-init\n",
		"C /usr\nC /usr/sbin\nC /usr/sbin/docker-init\n",
		merged + "A /usr/sbin/docker-init.extra\n", merged + "D /usr/bin/tool\n",
		merged + "A /opt/zagent/untracked\n",
	} {
		if workspaceOnly(changes) {
			t.Errorf("accepted %q", changes)
		}
	}
}
