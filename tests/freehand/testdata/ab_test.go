// Compiled only in the temporary integration tree with B's reference client.
package ab_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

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
	path := os.Getenv("ZA40_PREPARED")
	_, err = os.Stat(path)
	fresh := os.IsNotExist(err)
	if fresh {
		_, err = private.Exec(ctx, freehand.Schema)
		check(err)
		cmd := exec.CommandContext(ctx, os.Getenv("PGHOST")+"/sign", "-test.run=^TestPrepareSigned$")
		cmd.Env = []string{"PGHOST=" + os.Getenv("PGHOST"), "PGUSER=postgres", "PGDATABASE=channel", "ZA40_WEST=" + name + "_west", "ZA40_KEY=" + os.Getenv("ZA40_KEY"), "ZA40_PREPARED=" + path}
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		check(cmd.Run())
	}
	pub, err := os.ReadFile(os.Getenv("ZA40_KEY"))
	check(err)
	data, err := os.ReadFile(path)
	check(err)
	var batch []struct {
		Message       json.RawMessage
		Deliver, Read string
	}
	check(json.Unmarshal(data, &batch))
	calls, checks := 0, 0
	r := firstsend.Receiver{Platform: platform, MessageKey: pub,
		CheckSource: func(_ context.Context, s freehand.Scope, _, _, _ string) error {
			if s != (freehand.Scope{Ledger: "west", Operator: "worker", Agent: "buyer"}) {
				return errors.New("wrong scope")
			}
			return nil
		},
		CheckABReference: func(ctx context.Context, b oit.Binding, ledger, number string) error {
			checks++
			if number != "AB-1" {
				t.Fatal("wrong original reference")
			}
			return oit.CheckABReference(ctx, b, ledger, number)
		}}
	r.Inbox = freehand.Inbox{DB: private, Command: func(ctx context.Context, agent string) *exec.Cmd {
		calls++
		if agent != "buyer" {
			t.Fatal("wrong agent")
		}
		return exec.CommandContext(ctx, "docker", "exec", "-i", os.Getenv("ZA40_INBOX_BOX"), "python", "/tmp/capture.py", "python", "-I", "/opt/freehand-runtime.py")
	}}
	allow := os.Getenv("ZA40_ALLOW") == "true"
	if fresh {
		first := batch[0]
		changed := bytes.Replace(first.Message, []byte("AB-1"), []byte("AB-2"), 1)
		if r.DeliverPrepared(ctx, changed, first.Deliver) == nil || checks != 0 {
			t.Fatal("swapped document reached source")
		}
		// A host still probing the old columns cannot establish schema readiness.
		_, err = private.Exec(ctx, "ALTER TABLE freehand_messages DROP COLUMN turn")
		check(err)
		if !errors.Is(r.DeliverPrepared(ctx, first.Message, first.Deliver), freehand.ErrUnknown) || calls != 0 {
			t.Fatal("started with incomplete storage")
		}
		_, err = private.Exec(ctx, "ALTER TABLE freehand_messages ADD COLUMN turn bigint")
		check(err)
		missing := r
		missing.CheckABReference = nil
		if missing.DeliverPrepared(ctx, first.Message, first.Deliver) == nil {
			t.Fatal("missing checker accepted")
		}
	}
	for i, signed := range batch {
		var m freehand.Message
		check(json.Unmarshal(signed.Message, &m))
		before := checks
		err = r.DeliverPrepared(ctx, signed.Message, signed.Deliver)
		if (err == nil) != allow || checks != before+1 {
			t.Fatalf("delivery %d allow=%t checks=%d err=%v", i, allow, checks, err)
		}
		got, err := r.Read(ctx, m.MessageID, m.ConversationID, signed.Read)
		if (err == nil) != allow || allow && got != "recorded" || !allow && got != "" || checks != before+2 {
			t.Fatalf("read %d allow=%t checks=%d err=%v", i, allow, checks, err)
		}
	}
	if fresh && calls != 2 || !fresh && calls != 0 {
		t.Fatal("execution count", calls)
	}
	t.Log("allow", allow, "executions", calls, "source checks", checks)
}
