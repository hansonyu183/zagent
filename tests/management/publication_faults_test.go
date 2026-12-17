package management_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

// Run the compiled test from the repository root with an empty database,
// private engine and a fresh quota volume. No channel or task client runs.
func TestPublicationFaults(t *testing.T) {
	if os.Getenv("ZA40_FAULTS") != "1" {
		t.Skip("requires dedicated Freehand fault fixture")
	}
	const agent = "d40fault"
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	connect := func() *pgx.Conn {
		db, err := pgx.Connect(ctx, "")
		check(err)
		t.Cleanup(func() { db.Close(ctx) })
		return db
	}
	installer := freehandInstaller()
	t.Setenv("ZAGENT_FREEHAND_GATEWAY", installer.Gateway)
	var key [32]byte
	_, err := rand.Read(key[:])
	check(err)
	t.Setenv("ZAGENT_VAULT_KEY", hex.EncodeToString(key[:]))
	writer := connect()
	// A dedicated Agent without an OIT account exercises the owner check.
	var desired governance.Configuration
	check(pgx.BeginFunc(ctx, writer, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sandbox.Schema+governance.Schema+`
INSERT INTO gov_agents(id,department,owner_id,enabled) VALUES
 ('owner','test',NULL,true),('d40fault','test','owner',true);`)
		if err != nil {
			return err
		}
		_, err = governance.SaveKey(ctx, tx, governance.Key{ID: "fixture", Provider: "test", Account: "test", Secret: "synthetic"})
		if err != nil {
			return err
		}
		_, err = governance.Configure(ctx, tx, governance.Model{Agent: agent, Key: "fixture", Model: "probe", Rate: 1})
		if err != nil {
			return err
		}
		v, err := governance.SaveFramework(ctx, tx, governance.FrameworkEdit{Agent: agent, Framework: "freehand", Expected: new(int64), Native: json.RawMessage(`{"max_output_tokens":512}`)})
		if err == nil {
			desired = v.(governance.Configuration)
		}
		return err
	}))
	docker := func(args ...string) string {
		t.Helper()
		data, err := exec.Command("docker", append([]string{"-H", "unix://" + installer.Socket}, args...)...).Output()
		check(err)
		return strings.TrimSpace(string(data))
	}
	host := sandbox.New(installer.Socket, installer.Image, func(*http.Request) bool { return true })
	res := httptest.NewRecorder()
	host.ServeHTTP(res, httptest.NewRequest("POST", "/sandboxes/"+agent, strings.NewReader(`{"cpus":1,"memoryMiB":512,"diskMiB":256}`)))
	if res.Code != 201 {
		t.Fatal("create", res.Code)
	}
	id := docker("inspect", "-f", "{{.Id}}", "zagent-"+agent)
	t.Cleanup(func() { docker("rm", "-fv", id) })
	docker("start", id)

	install := func() pgx.Tx {
		tx, err := writer.Begin(ctx)
		check(err)
		_, err = governance.InstallPaused(ctx, tx, installer, agent, id, desired.DesiredVersion)
		check(err)
		return tx
	}
	observer := connect()
	observe := func(phase string, committed bool) string {
		t.Helper()
		// ReadConfiguration acquires the Agent row after the writer releases it.
		tx, err := observer.Begin(ctx)
		check(err)
		value, err := governance.ReadConfiguration(ctx, tx, governance.Target{Agent: agent})
		check(err)
		got := value.(governance.Configuration)
		var applied int64
		if committed {
			check(tx.QueryRow(ctx, `SELECT version FROM sandbox_installations JOIN gov_loads USING(agent,container_id,version,digest)
 WHERE agent=$1 AND container_id=$2 AND digest=$3 AND framework_version=$4`,
				agent, id, desired.Digest, installer.FrameworkVersion).Scan(&applied))
			if applied != desired.DesiredVersion {
				t.Fatal(phase, "committed version mismatch")
			}
		} else {
			check(tx.QueryRow(ctx, `SELECT 1 WHERE NOT EXISTS(SELECT FROM sandbox_installations WHERE agent=$1)
 AND NOT EXISTS(SELECT FROM gov_loads WHERE agent=$1)`, agent).Scan(nil))
		}
		if got.Digest != desired.Digest || got.DesiredVersion != desired.DesiredVersion || got.AppliedVersion != applied {
			t.Fatal(phase, "governance mismatch")
		}
		check(tx.Rollback(ctx))
		// --load rewrites native settings. Inspect persisted state first.
		var settings struct {
			Model  string
			Tokens int `json:"max_output_tokens"`
		}
		check(json.Unmarshal([]byte(docker("exec", id, "cat", "/workspace/.freehand/config.json")), &settings))
		if settings.Model != desired.Model || settings.Tokens != 512 {
			t.Fatal(phase, "native settings mismatch")
		}
		var r struct {
			Type, Digest, Model, FrameworkVersion string
			Valid, Loaded                         bool
		}
		check(json.Unmarshal([]byte(docker("exec", id, "python", "-I", "/opt/freehand-runtime.py", "--load")), &r))
		if r.Type != "configuration" || !r.Valid || !r.Loaded || r.Model != desired.Model || r.FrameworkVersion != installer.FrameworkVersion || r.Digest != desired.Digest {
			t.Fatal(phase, "native load mismatch")
		}
		started := docker("inspect", "-f", "{{.State.StartedAt}}", id)
		t.Logf("%s id=%.12s started=%s recorded=%t applied=%d native=%.12s", phase, id, started, committed, got.AppliedVersion, r.Digest)
		return started
	}
	check(install().Rollback(ctx))
	observe("rollback", false)
	// Flush COMMIT but never consume its response. Observe on a separate
	// connection before discarding the writer and its unread result.
	install()
	writer.PgConn().Exec(ctx, "COMMIT")
	before := observe("lost-reply", true)
	check(writer.Close(ctx))
	docker("restart", "-t", "1", id)
	if observe("same-container-restart", true) == before {
		t.Fatal("start time unchanged")
	}
}
