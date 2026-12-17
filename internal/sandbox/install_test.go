package sandbox_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

func TestFreehandInstall(t *testing.T) {
	if os.Getenv("ZAGENT_INSTALL_TEST") != "1" {
		t.Skip("requires isolated engine, quota volume and temporary PostgreSQL database")
	}
	ctx := context.Background()
	const agent = "a40probe"
	const path = "/etc/zagent-freehand.json"
	docker, call, _ := dockerHost(t, "za40:install")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgx.Connect(ctx, "")
	check(err)
	defer db.Close(ctx)
	_, err = db.Exec(ctx, sandbox.Schema)
	check(err)
	f := sandbox.FreehandInstaller{
		Socket: os.Getenv("ZAGENT_SOCKET"), Adapter: "../../adapters/freehand/runtime.py",
		Gateway: "https://gateway.test/v1", Image: docker("image", "inspect", "-f", "{{.Id}}", "za40:install"), FrameworkVersion: "0.1.5",
	}
	publication := func(version int64, message, model string) sandbox.Publication {
		raw := fmt.Sprintf(`{"enterprise":"company","department":"sales","agent":%q,"model":%q,"gateway":"https://gateway.test/v1"}`, message, model)
		cmd := exec.Command("python3", "-I", f.Adapter, "--validate", model, f.Gateway)
		cmd.Stdin = strings.NewReader(raw)
		result, err := cmd.Output()
		check(err)
		var r struct{ Digest string }
		check(json.Unmarshal(result, &r))
		return sandbox.Publication{AgentID: agent, Framework: "freehand", Version: version, Digest: r.Digest, Snapshot: json.RawMessage(raw)}
	}
	p := publication(1, "first", "probe")
	publish := func(installer sandbox.FreehandInstaller, p sandbox.Publication, model string, success bool) sandbox.Installation {
		t.Helper()
		var got sandbox.Installation
		err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			var e error
			got, e = installer.Install(ctx, tx, p, model)
			return e
		})
		if success {
			if err != nil {
				t.Fatal(err)
			}
			if !got.Valid || !got.Loaded || got.AgentID != agent || got.Image != f.Image ||
				got.Framework != p.Framework || got.FrameworkVersion != "0.1.5" || got.Model != model || got.Digest != p.Digest ||
				got.InstalledVersion != p.Version || got.ContainerID != docker("inspect", "-f", "{{.Id}}", "zagent-"+agent) {
				t.Fatal("receipt mismatch")
			}
		} else if err == nil || got != (sandbox.Installation{}) {
			t.Fatal("unexpected success")
		}
		return got
	}
	// A Docker name alone is not evidence of ownership.
	other := docker("create", "--name", "zagent-"+agent, "--network=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--label", "com.zagent.agent=other", f.Image)
	_, code := sandbox.OwnedID(ctx, f.Socket, agent)
	docker("rm", other)
	if code != 409 {
		t.Fatal("owner mismatch accepted")
	}
	call("POST", agent, `{"cpus":1,"memoryMiB":512,"diskMiB":256}`, 201)
	t.Cleanup(func() { docker("rm", "-fv", "zagent-"+agent) })
	call("POST", agent+"/start", "", 204)
	inspect := func(format string) string { return docker("inspect", "-f", format, "zagent-"+agent) }
	t.Log(inspect(`{{.Image}} {{.Config.User}} {{.HostConfig.ReadonlyRootfs}} {{range .Mounts}}{{.Name}} {{.Destination}} {{.RW}} {{end}}`))
	id := inspect("{{.Id}}")
	run := func(script string) string { return docker("exec", id, "sh", "-ec", script) }
	run("test ! -e " + path)
	// A missing loaded field is not an explicit false validation result.
	incomplete := f
	incomplete.Adapter = filepath.Join(t.TempDir(), "incomplete.py")
	check(os.WriteFile(incomplete.Adapter, []byte(fmt.Sprintf(`print('{"type":"configuration","valid":true,"digest":"%s"}')`, p.Digest)), 0600))
	publish(incomplete, p, "probe", false)
	wrong := f
	wrong.Image = docker("image", "inspect", "-f", "{{.Id}}", "za40:base")
	publish(wrong, p, "probe", false)
	publish(f, p, "other", false)
	bad := p
	bad.Digest = strings.Repeat("0", 64)
	publish(f, bad, "probe", false)
	run("test ! -e " + path)
	broken := f
	broken.FrameworkVersion = "0.0.0"
	publish(broken, p, "probe", false)
	run("test ! -e " + path)
	first := publish(f, p, "probe", true)
	t.Logf("receipt %+v", first)
	if run("stat -Lc '%u:%g:%a' "+path) != "0:0:444" || inspect("{{.HostConfig.ReadonlyRootfs}} {{.HostConfig.NetworkMode}}") != "true none" {
		t.Fatal("unsafe sandbox")
	}
	run("test ! -w /etc && test ! -w /run/zagent && test ! -w " + path)
	original := run("cat " + path)
	if original != string(p.Snapshot) {
		t.Fatal("host metadata or unexpected content")
	}
	inode := run("stat -Lc %i " + path)
	p.Version = 2
	p.Snapshot = json.RawMessage(`{"model":"probe","agent":"first","department":"sales","enterprise":"company","gateway":"https://gateway.test/v1"}`)
	publish(f, p, "probe", true)
	if run("stat -Lc %i "+path) != inode || run("cat "+path) != original {
		t.Fatal("same content replaced")
	}
	next := publication(3, "replacement", "probe")
	// A competing lifecycle operation holds the same row during rebuild.
	peer, err := pgx.Connect(ctx, "")
	check(err)
	defer peer.Close(ctx)
	lock, err := peer.Begin(ctx)
	check(err)
	defer lock.Rollback(ctx)
	_, err = lock.Exec(ctx, "SELECT agent FROM sandbox_schedule WHERE agent=$1 FOR UPDATE", agent)
	check(err)
	_, err = db.Exec(ctx, "SET lock_timeout='150ms'")
	check(err)
	publish(f, next, "probe", false)
	check(lock.Rollback(ctx))
	if run("cat "+path) != original {
		t.Fatal("competing publication")
	}
	run("ln -sf /dev/null .freehand/AGENTS.md")
	publish(f, next, "probe", false)
	if run("cat "+path) != original {
		t.Fatal("failed load changed snapshot")
	}
	run("rm .freehand/AGENTS.md")
	var version int64
	check(db.QueryRow(ctx, "SELECT version FROM sandbox_installations WHERE agent=$1 AND container_id=$2", agent, id).Scan(&version))
	if version != 2 {
		t.Fatal("failed load recorded")
	}
	publish(f, next, "probe", true)
	publish(f, next, "probe", true)
	publish(f, p, "probe", false)
	p.Version = next.Version
	publish(f, p, "probe", false)
	run("grep -q replacement .freehand/AGENTS.md")
	if run("cat "+path) != string(next.Snapshot) {
		t.Fatal("stale installation")
	}
	t.Log("read-only, idempotent, rollback, stale publication verified")
	run("touch /workspace/durable")
	volume := inspect(`{{range .Mounts}}{{if eq .Destination "/run/zagent"}}{{.Name}}{{end}}{{end}}`)
	call("POST", agent+"/stop", "", 204)
	call("POST", agent+"/rebuild", "", 204)
	call("POST", agent+"/start", "", 204)
	id = inspect("{{.Id}}")
	if id == first.ContainerID || docker("volume", "ls", "--filter", "name="+volume, "-q") != "" {
		t.Fatal("container or configuration volume reused")
	}
	run("test -f /workspace/durable && test ! -e " + path)
	_, err = db.Exec(ctx, "INSERT INTO sandbox_holds VALUES($1,'quarantined')", agent)
	check(err)
	publish(f, next, "probe", false)
	_, err = db.Exec(ctx, "DELETE FROM sandbox_holds WHERE agent=$1", agent)
	check(err)
	publish(f, next, "other", false)
	run("test ! -e " + path)
	current := publication(4, "current", "other")
	publish(f, current, "other", true)
	if run("cat "+path) != string(current.Snapshot) {
		t.Fatal("stale configuration after rebuild")
	}
	t.Log("rebuild retained workspace, required fresh publication matching current model")
}
