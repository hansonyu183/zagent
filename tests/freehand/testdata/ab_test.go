// Run by the isolated Freehand and RPC AB acceptance fixtures.
package ab_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/adapters/rpc"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type signed struct {
	Message       json.RawMessage
	Deliver, Read string
}

func TestAB(t *testing.T) {
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	name := os.Getenv("ZA39_DATABASE")
	platform, err := pgxpool.New(ctx, "dbname="+name)
	check(err)
	defer platform.Close()
	private, err := pgxpool.New(ctx, "dbname=inbox")
	check(err)
	defer private.Close()
	target, socket := os.Getenv("ZA49_TARGET"), os.Getenv("ZAGENT_SOCKET")
	path := os.Getenv("ZA40_PREPARED")
	_, err = os.Stat(path)
	fresh := os.IsNotExist(err)
	if fresh {
		_, err = private.Exec(ctx, freehand.Schema)
		check(err)
		cmd := exec.CommandContext(ctx, os.Getenv("PGHOST")+"/sign", "-test.run=^TestPrepareSigned$")
		cmd.Env = []string{"PGHOST=" + os.Getenv("PGHOST"), "PGUSER=postgres", "PGDATABASE=channel", "ZA40_WEST=" + name + "_west", "ZA40_KEY=" + os.Getenv("ZA40_KEY"), "ZA40_PREPARED=" + path}
		if os.Getenv("ZA44_HISTORY") == "1" {
			cmd.Env = append(cmd.Env, "ZA44_HISTORY=1")
		} else if target != "" {
			cmd.Env = append(cmd.Env, "ZA49_HOLD=1")
		}
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		check(cmd.Run())
	}
	pub, err := os.ReadFile(os.Getenv("ZA40_KEY"))
	check(err)
	data, err := os.ReadFile(path)
	check(err)
	var batch []signed
	check(json.Unmarshal(data, &batch))
	if os.Getenv("ZA44_HISTORY") == "1" {
		history(t, firstsend.Receiver{Platform: platform, MessageKey: pub, Inbox: freehand.Inbox{DB: private}, CheckABReference: oit.CheckABReference}, batch)
		return
	}
	calls, checks := 0, 0
	allow := os.Getenv("ZA40_ALLOW") == "true"
	partial := os.Getenv("ZA40_PARTIAL") == "true"
	expected := []string{"AB-2", "AB-1"}
	if !allow && !partial {
		expected = expected[:1]
	}
	if target != "" && fresh {
		// The disposable ledger has a single synthetic buyer. Preserve #69's
		// reader template while composing the same RPC shell policy as #113.
		_, err = platform.Exec(ctx, `INSERT INTO gov_templates VALUES('runtime','{"tool:shell":"allow"}');
 INSERT INTO gov_assignments VALUES('department:test','runtime')`)
		check(err)
	}
	var started time.Time
	r := firstsend.Receiver{Platform: platform, MessageKey: pub,
		CheckSource: func(ctx context.Context, s freehand.Scope, purpose, _, _ string) error {
			if s != (freehand.Scope{Ledger: "west", Operator: "worker", Agent: "buyer"}) {
				return errors.New("wrong scope")
			}
			if target != "" && purpose == "deliver" {
				return pgx.BeginFunc(ctx, platform, func(tx pgx.Tx) error {
					policies, err := governance.Policies(ctx, tx, []string{s.Agent})
					if err != nil {
						return err
					}
					if !policies[s.Agent].AllowsCall("shell") {
						return governance.Forbidden
					}
					return nil
				})
			}
			return nil
		},
		CheckABReference: func(ctx context.Context, b oit.Binding, ledger, number string) error {
			if number != expected[checks%len(expected)] {
				t.Fatal("wrong original order")
			}
			checks++
			err := oit.CheckABReference(ctx, b, ledger, number)
			if (err == nil) != (allow || partial && number == "AB-2") {
				t.Fatal("unexpected current visibility", number)
			}
			return err
		}}
	r.Inbox = freehand.Inbox{DB: private, Command: func(ctx context.Context, agent string) *exec.Cmd {
		calls++
		if agent != "buyer" {
			t.Fatal("wrong agent")
		}
		if target != "" {
			command := rpc.Command(socket, target)
			if calls == 1 {
				id, code := sandbox.OwnedID(ctx, socket, agent)
				if !fresh || code != 200 || id != target || command(ctx, agent) != nil {
					t.Fatal("expected pinned cold target")
				}
				if code := sandbox.Wake(ctx, platform, socket, agent); code != 204 {
					t.Fatal("wake", code)
				}
				started = sandbox.StartedAt(ctx, socket, agent, target)
			}
			return command(ctx, agent)
		}
		return exec.CommandContext(ctx, "docker", "exec", "-i", os.Getenv("ZA40_INBOX_BOX"), "python", "/tmp/capture.py", "python", "-I", "/opt/freehand-runtime.py")
	}}
	if fresh {
		first := batch[0]
		changed := bytes.Replace(first.Message, []byte("AB-1"), []byte("AB-2"), 1)
		if r.DeliverPrepared(ctx, changed, first.Deliver) == nil || checks != 0 {
			t.Fatal("swapped document reached source")
		}
		// A host still probing the old columns cannot establish schema readiness.
		_, err = private.Exec(ctx, "ALTER TABLE freehand_messages DROP COLUMN ab_selection")
		check(err)
		if !errors.Is(r.DeliverPrepared(ctx, first.Message, first.Deliver), freehand.ErrUnknown) || calls != 0 {
			t.Fatal("started with incomplete storage")
		}
		_, err = private.Exec(ctx, "ALTER TABLE freehand_messages ADD COLUMN ab_selection jsonb")
		check(err)
		missing := r
		missing.CheckABReference = nil
		if missing.DeliverPrepared(ctx, first.Message, first.Deliver) == nil {
			t.Fatal("missing checker accepted")
		}
	}
	if target != "" {
		if partial {
			held := batch[4]
			if r.DeliverPrepared(ctx, held.Message, held.Deliver) == nil || checks != len(expected) {
				t.Fatal("first delivery after revocation bypassed source check")
			}
		}
		batch = batch[:4]
	}
	for i, signed := range batch {
		var m freehand.Message
		check(json.Unmarshal(signed.Message, &m))
		before := checks
		err = r.DeliverPrepared(ctx, signed.Message, signed.Deliver)
		if (err == nil) != allow || checks != before+len(expected) {
			t.Fatalf("delivery %d allow=%t checks=%d err=%v", i, allow, checks, err)
		}
		want := "recorded"
		if target != "" && i >= 2 {
			want = "continued"
		}
		got, err := r.Read(ctx, m.MessageID, m.ConversationID, signed.Read)
		if (err == nil) != allow || allow && got != want || !allow && got != "" || checks != before+2*len(expected) {
			t.Fatalf("read %d allow=%t checks=%d err=%v", i, allow, checks, err)
		}
	}
	if fresh && calls != 2 || !fresh && calls != 0 {
		t.Fatal("execution count", calls)
	}
	if target != "" && fresh && (started.IsZero() || !sandbox.StartedAt(ctx, socket, "buyer", target).Equal(started)) {
		t.Fatal("hot delivery changed sandbox generation")
	}
	t.Log("allow", allow, "partial", partial, "executions", calls, "source checks", checks)
}
