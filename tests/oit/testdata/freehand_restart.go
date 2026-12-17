// Compiled only in the temporary #122 + #132 acceptance tree.
package oit_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/organization"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/internal/taskclient"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestFreehandRestart(t *testing.T) {
	queuedRestart(t, func(ctx context.Context, q scheduler.Queue, ids *oit.Service, command restartTool) (resumeBatch, func(string, string)) {
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		db := q.DB
		dir := os.Getenv("ZA39_BIN")
		name := os.Getenv("ZA39_DATABASE")
		inbox, err := pgxpool.New(ctx, "dbname="+name+"_inbox")
		must(err)
		t.Cleanup(inbox.Close)
		_, err = inbox.Exec(ctx, freehand.Schema)
		must(err)
		directory, err := organization.New(ctx, db, ids, func(context.Context, string) (organization.Snapshot, error) {
			return organization.Snapshot{Ledger: "east", People: []organization.Person{{Operator: "worker", State: organization.Active, Top: true}}}, nil
		})
		must(err)
		must(directory.Refresh(ctx, "east"))
		_, err = db.Exec(ctx, sandbox.Schema)
		must(err)
		material := make([]byte, 48)
		_, err = rand.Read(material)
		must(err)
		t.Setenv("ZAGENT_VAULT_KEY", hex.EncodeToString(material[:32]))
		must(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			if _, err := governance.SaveKey(ctx, tx, governance.Key{ID: "local", Provider: "script", Account: "test", Secret: hex.EncodeToString(material[32:])}); err != nil {
				return err
			}
			if _, err := governance.Configure(ctx, tx, governance.Model{Agent: "buyer", Key: "local", Model: "probe", Rate: 2}); err != nil {
				return err
			}
			_, err := governance.SaveFramework(ctx, tx, governance.FrameworkEdit{Agent: "buyer", Framework: "freehand", Native: json.RawMessage("{}"), Expected: new(int64)})
			return err
		}))
		install := exec.CommandContext(ctx, dir+"/zagent-first-install", "-agent", "buyer", "-disk", "256", "-version", "1")
		install.Env = append(os.Environ(), "PGDATABASE="+name)
		install.Stderr = os.Stderr
		raw, err := install.Output()
		must(err)
		var receipt sandbox.Installation
		must(json.Unmarshal(raw, &receipt))
		cid := receipt.ContainerID
		t.Cleanup(func() { must(exec.Command("docker", "rm", "-fv", cid).Run()) })
		mode, err := exec.Command("docker", "inspect", "-f", "{{.HostConfig.NetworkMode}}", cid).Output()
		must(err)
		if string(mode) != "none\n" {
			t.Fatal("expected offline sandbox")
		}

		var sources trace
		sources.calls = make(map[string][]string)
		socket := dir + "/ab.sock"
		t.Setenv(oit.ABReferenceSocket, socket)
		server := command(ctx, "-ab-reference", sources.listen(t))
		must(server.Start())
		t.Cleanup(func() { server.Process.Signal(os.Interrupt); must(server.Wait()) })
		for i := 0; ; i++ {
			if _, err := os.Stat(socket); err == nil {
				break
			}
			if i == 100 {
				t.Fatal("reference service unavailable")
			}
			time.Sleep(30 * time.Millisecond)
		}
		client := taskclient.Client{Queue: q, Directory: directory, Runs: &freehandhost.TaskRuns{}, Returns: inbox, Tool: func(ctx context.Context, agent string) *exec.Cmd { return command(ctx, agent, "") }}
		resume := func(b scheduler.Batch, c scheduler.TimeClaim) scheduler.Request {
			ref := fmt.Sprintf("ab:%s:%d", c.TaskID, b.ID)
			checking := b.Attempt == 3 && c.State == "checking" && c.Reference == ref
			if !checking && !(b.Attempt == 2 && c.State == "running" && c.Reference == "") {
				t.Fatal("unexpected turn")
			}
			evidence, err := client.Run(ctx, "buyer", b.ID, b.Attempt)
			// Drop the first completion report. The next claim can only reconcile.
			report := scheduler.Request{Action: "unknown", ID: b.ID, Attempt: b.Attempt}
			if c.Target.Ledger == "east" {
				must(err)
				if evidence != ref {
					t.Fatal("wrong native receipt")
				}
				if checking {
					report.Action, report.Evidence = "verified", evidence
				}
			} else {
				if !errors.Is(err, freehand.ErrUnknown) || evidence != "" {
					t.Fatalf("expected unresolved revoked read, got %v", err)
				}
				if checking {
					report.Action, report.Evidence = "unresolved", "no terminal receipt"
				}
			}
			return report
		}
		verify := func(checkpoint, amount string) {
			// Compare the stored input to the independent user API and ledger value.
			fingerprint := (freehand.Message{Entry: "business", Text: fmt.Sprintf(`收货查询结果，仅确认接收。{"nativeAmount":"%s"}`, amount), Context: freehand.References{Document: &freehand.Document{Ledger: "east", Type: "AB", Number: "AB-1"}}}).Fingerprint()
			var ok bool
			must(inbox.QueryRow(ctx, `SELECT count(*)=1 AND count(*) FILTER(WHERE message_id=$1 AND conversation=$1 AND agent='buyer'
 AND ledger='east' AND operator_id='worker' AND ab_number='AB-1' AND turn=1 AND native_session IS NOT NULL AND reply='received' AND fingerprint=$2)=1 FROM freehand_messages`, checkpoint, fingerprint[:]).Scan(&ok))
			if !ok {
				t.Fatal("wrong native delivery")
			}
			log, err := exec.Command("docker", "exec", cid, "cat", "/workspace/receipt.calls").Output()
			must(err)
			if string(log) != "work\nreturn\nwork\n" {
				t.Fatalf("unexpected native turns %q", log)
			}
			sources.Lock()
			defer sources.Unlock()
			var want []string
			for range 3 {
				want = append(want, "/api/v1/_agent/exchange", "/api/v1/_session", "/api/v1/sup/v_ab/by-number/AB-1")
			}
			if len(sources.calls) != 1 || !slices.Equal(sources.calls["east"], want) {
				t.Fatalf("unexpected reference checks %v", sources.calls)
			}
			t.Log("one east business read, three separate source checks, one native reply; west held without return")
		}
		return resume, verify
	})
}
