package hot_test

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/tests/management/testdata/dispatch"
	"github.com/jackc/pgx/v5/pgxpool"
)

type actor struct{ Ledger, Operator string }
type receipt struct{ MessageID, ConversationID, State, Reply string }

// The fixture owns both ends of the private pipes. Only the public key is
// installed on the Receiver. Each channel child gets a fresh employee session.
func TestHot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	platform, err := pgxpool.New(ctx, "dbname=postgres")
	must(err)
	defer platform.Close()
	inbox, err := pgxpool.New(ctx, "dbname=inbox")
	must(err)
	defer inbox.Close()
	pub, key, err := ed25519.GenerateKey(nil)
	must(err)
	var send *json.Encoder
	var recv *json.Decoder
	host, err := dispatch.Open(ctx, platform, inbox, pub, func(_ context.Context, l, o string) error {
		if err := send.Encode(actor{l, o}); err != nil {
			return err
		}
		var active bool
		if recv.Decode(&active) != nil || !active {
			return errors.New("employee check failed")
		}
		return nil
	})
	must(err)
	var original receipt
	for _, entry := range []string{"chat", "business"} {
		cmd := exec.CommandContext(ctx, os.Getenv("ZA46_CHANNEL"), "-config", os.Getenv("PGHOST")+"/config")
		cmd.Env = []string{"PGHOST=" + os.Getenv("PGHOST"), "PGUSER=postgres", "ZA46_ENTRY=" + entry}
		cmd.Stderr = os.Stderr
		in, err := cmd.StdinPipe()
		must(err)
		out, err := cmd.StdoutPipe()
		must(err)
		must(cmd.Start())
		defer func() {
			if cmd.ProcessState == nil {
				cancel()
				cmd.Wait()
			}
		}()
		send, recv = json.NewEncoder(in), json.NewDecoder(out)
		must(send.Encode(key))
		var who actor
		must(recv.Decode(&who))
		target, err := host.Probe(ctx, who.Ledger, who.Operator)
		must(err)
		if target == nil {
			t.Fatal("expected hot receiver")
		}
		must(send.Encode(true))
		var request struct {
			Message json.RawMessage
			Proof   string
		}
		must(recv.Decode(&request))
		if entry == "chat" {
			must(target.DeliverPrepared(ctx, request.Message, request.Proof))
			// Drop the connection only after persistence, before any acknowledgement.
			must(in.Close())
			must(recv.Decode(&original))
			if original.MessageID == "" || original.ConversationID == "" {
				t.Fatal("missing original identifiers")
			}
		} else {
			var ids receipt
			must(json.Unmarshal(request.Message, &ids))
			if ids != original {
				t.Fatal("retry changed identifiers")
			}
			reply, err := target.Read(ctx, ids.MessageID, ids.ConversationID, request.Proof)
			must(err)
			ids.Reply, ids.State = reply, "completed"
			must(send.Encode(nil))
			must(send.Encode(ids))
			var got receipt
			must(recv.Decode(&got))
			if got != ids {
				t.Fatal("read receipt changed")
			}
			must(in.Close())
		}
		must(cmd.Wait())
		if host.Calls != 1 {
			t.Fatal("expected one model call")
		}
		t.Log(entry, "channel exited, one model call")
	}
}
