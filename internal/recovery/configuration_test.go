package recovery

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/internal/toolkit"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
)

// Exclusive disposable engine and quota volume. No channel or worker runs here.
func TestConfigurationRecovery(t *testing.T) {
	name := os.Getenv("ZA39_DATABASE")
	if name == "" || os.Getenv("ZAGENT_CONFIG_RESTORE_TEST") != "1" {
		t.Skip("run tests/oit/identity.sh configuration")
	}
	const agent = "a52cfg"
	ctx := context.Background()
	check, pool := recoveryFixture(t, ctx)
	cwd, err := os.Getwd()
	check(err)
	check(os.Chdir("../..")) // governance validates with the repository adapter
	t.Cleanup(func() { check(os.Chdir(cwd)) })
	t.Setenv("PGDATABASE", name)
	t.Setenv("ZAGENT_FREEHAND_GATEWAY", "https://gateway.test/v1")
	key := func() string {
		b := make([]byte, 32)
		_, err := rand.Read(b)
		check(err)
		return fmt.Sprintf("%x", b)
	}
	root := t.TempDir()
	repo := Target{filepath.Join(root, "repo"), filepath.Join(root, "key")}
	check(os.WriteFile(repo.PasswordFile, []byte(key()), 0600))
	_, err = repo.run(ctx, "", "init")
	check(err)
	src := pool(name)
	s := Service{
		DB: src, Socket: os.Getenv("ZAGENT_SOCKET"), Image: os.Getenv("ZAGENT_IMAGE"),
		Config: Config{Targets: []Target{repo}, Assets: filepath.Join(root, "assets")},
	}
	check(os.Mkdir(s.Assets, 0700))
	_, err = src.Exec(ctx, sandbox.Schema+governance.Schema+toolkit.Schema)
	check(err)
	check(s.Setup(ctx))
	installer := sandbox.FreehandInstaller{
		Socket: s.Socket, Image: s.Image, Gateway: os.Getenv("ZAGENT_FREEHAND_GATEWAY"),
		FrameworkVersion: "0.1.5", Adapter: governance.FreehandAdapter,
	}
	activate := func() {
		identities, err := oit.New(ctx, s.DB, oittest.Server, nil, nil)
		check(err)
		d := governance.Directory{Identities: identities}
		b := oit.Binding{Agent: agent, Identity: oit.Identity{Ledger: "east", Operator: "worker"}}
		check(pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			if s.DB == src {
				_, err := d.Create(ctx, tx, governance.Agent{ID: agent, Department: "sales", Kind: oit.User, Ledger: b.Ledger, Operator: b.Operator})
				return err
			}
			_, err := d.Associate(ctx, tx, governance.Association{Agent: agent, Ledger: b.Ledger, Operator: b.Operator})
			return err
		}))
		check(identities.Connect(ctx, b, oittest.LoginAs(t, b.Ledger, b.Operator).Token))
		check(pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			enabled := true
			_, err := d.Activate(ctx, tx, governance.Activation{Agent: agent, Enabled: &enabled})
			return err
		}))
		if code := sandbox.Wake(ctx, s.DB, s.Socket, agent); code != 204 {
			t.Fatal("wake", code)
		}
	}
	configure := func(model string) {
		t.Setenv("ZAGENT_VAULT_KEY", key())
		check(pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			_, err := governance.SaveKey(ctx, tx, governance.Key{ID: model, Provider: "fixture", Account: agent, Secret: key()})
			check(err)
			_, err = governance.Configure(ctx, tx, governance.Model{Agent: agent, Key: model, Model: model, Rate: 1})
			check(err)
			var zero int64
			_, err = governance.SaveInstruction(ctx, tx, governance.EditInstruction{Scope: "agent:" + agent, Content: &model, Expected: &zero})
			check(err)
			_, err = governance.SaveFramework(ctx, tx, governance.FrameworkEdit{Agent: agent, Framework: "freehand", Expected: &zero, Native: json.RawMessage("{}")})
			return err
		}))
	}
	read := func() governance.Configuration {
		var c governance.Configuration
		check(pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			v, err := governance.ReadConfiguration(ctx, tx, governance.Target{Agent: agent})
			check(err)
			c = v.(governance.Configuration)
			return nil
		}))
		return c
	}
	install := func(id string) error {
		return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			_, err := governance.InstallPaused(ctx, tx, installer, agent, id, 1)
			return err
		})
	}
	containers, err := s.docker(ctx, "ps", "-aq").Output()
	check(err)
	if len(containers) != 0 {
		t.Fatal("requires empty dedicated Docker engine")
	}
	old, err := sandbox.Recreate(ctx, s.Socket, s.Image, agent, sandbox.Environment{NanoCPUs: 1e9, Memory: 512 << 20, DiskMiB: 256})
	check(err)
	removed := false
	t.Cleanup(func() {
		if !removed {
			check(s.docker(ctx, "rm", "-fv", old).Run())
		}
	})
	activate()
	check(s.docker(ctx, "exec", old, "sh", "-ec", "set -C; mkdir .freehand; echo saved >AGENTS.md").Run())
	configure("previous")
	check(install(old))
	before := read()
	if before.AppliedVersion != 1 {
		t.Fatal("missing baseline")
	}
	saved, err := s.Run(ctx, "manual", Request{})
	check(err)
	snapshot := saved.([]Receipt)[0].ID
	check(pgx.BeginFunc(ctx, src, func(tx pgx.Tx) error {
		_, err := governance.Revoke(ctx, tx, governance.KeyID{ID: "previous"})
		return err
	}))
	target := "za_restore_" + name
	check(s.Recover(ctx, 0, snapshot, filepath.Join(root, "restore"), target))
	t.Cleanup(func() {
		_, err := src.Exec(ctx, "DROP DATABASE "+pgx.Identifier{target}.Sanitize())
		check(err)
	})
	s.DB = pool(target)
	var clean bool
	check(s.DB.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM sandbox_installations) AND NOT EXISTS(SELECT FROM gov_loads)
 AND NOT EXISTS(SELECT FROM gov_frameworks) AND NOT EXISTS(SELECT FROM gov_instructions)
 AND NOT EXISTS(SELECT FROM gov_models) AND NOT EXISTS(SELECT FROM gov_keys)`).Scan(&clean))
	if !clean || sandbox.Wake(ctx, s.DB, s.Socket, agent) != 409 {
		t.Fatal("import not quarantined")
	}
	check(Reconcile(ctx, target, name, snapshot, agent, ""))
	// Empty only the disposable fixture files before reusing the quota disk.
	check(s.docker(ctx, "exec", old, "sh", "-ec", "rm AGENTS.md .freehand/config.json .freehand/AGENTS.md .freehand/runtime.lock; rmdir .freehand").Run())
	check(s.docker(ctx, "rm", "-fv", old).Run())
	removed = true
	_, err = s.Run(ctx, "restore", Request{Agent: agent, Snapshot: snapshot})
	check(err)
	id, code := sandbox.OwnedID(ctx, s.Socket, agent)
	if code != 200 || id == old {
		t.Fatal("missing replacement container")
	}
	t.Cleanup(func() { check(s.docker(ctx, "rm", "-fv", id).Run()) })
	if sandbox.Wake(ctx, s.DB, s.Socket, agent) != 409 {
		t.Fatal("restored target not held")
	}
	activate()
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		_, err := governance.Reserve(ctx, tx, governance.Reservation{Agent: agent, Tokens: 1})
		return err
	}); err != governance.Forbidden || install(id) != governance.Conflict {
		t.Fatal("historical authorization reused")
	}
	check(s.docker(ctx, "exec", id, "sh", "-ec", `test "$(cat AGENTS.md)" = saved; test ! -e /etc/zagent-freehand.json`).Run())
	out, err := s.docker(ctx, "exec", id, "python", "-I", "/opt/freehand-runtime.py", "--load").Output()
	var rejected struct{ Valid, Loaded *bool }
	if err == nil || json.Unmarshal(out, &rejected) != nil || rejected.Valid == nil || *rejected.Valid || rejected.Loaded == nil || *rejected.Loaded {
		t.Fatal("expected explicit load rejection")
	}
	// The native CLI reads the workspace even without the adapter snapshot.
	check(s.docker(ctx, "exec", id, "python", "-I", "-c", `from freehand import session
from pathlib import Path
root = Path("/workspace")
assert session.new_config(root, interactive=False).get("model") != "previous"
assert "previous" not in session.context_block(root, project=False)
assert not (root / ".freehand/config.json").exists()
assert not (root / ".freehand/AGENTS.md").exists()`).Run())
	t.Log("restored work file, no previous model or instructions, reservation and load denied")
	configure("current")
	if install(old) != governance.Conflict {
		t.Fatal("accepted obsolete container")
	}
	pending := read()
	if pending.DesiredVersion != 1 || pending.AppliedVersion != 0 || pending.Digest == before.Digest {
		t.Fatal("not pending")
	}
	check(install(id))
	check(s.docker(ctx, "exec", id, "python", "-I", "-c", `import json
from pathlib import Path
home = Path("/workspace/.freehand")
assert json.loads((home / "config.json").read_text())["model"] == "current"
assert (home / "AGENTS.md").read_text().strip() == "current"`).Run())
	after := read()
	if after.AppliedVersion != 1 || after.Digest != pending.Digest || after.Model != "current" {
		t.Fatal("missing new publication")
	}
	var matched bool
	check(s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT FROM sandbox_installations JOIN gov_loads USING(agent,container_id,version,digest)
 WHERE agent=$1 AND container_id=$2 AND version=1 AND digest=$3)`, agent, id, pending.Digest).Scan(&matched))
	if !matched {
		t.Fatal("installation and governance receipts disagree")
	}
	t.Logf("same version 1, new target %s -> %s, applied 0 -> 1, digest %s -> %s", old[:12], id[:12], before.Digest[:12], after.Digest[:12])
}
