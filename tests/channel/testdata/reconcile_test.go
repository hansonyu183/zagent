// Compiled alongside the pinned employee Dispatch in a disposable workspace.
package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"os/exec"
	"testing"

	"github.com/hansonyu183/oit-go/internal/firstsend"
	"github.com/hansonyu183/oit-go/internal/identity"
	"github.com/hansonyu183/oit-go/internal/infra/postgres"
	"github.com/hansonyu183/zagent/adapters/channel"
	"github.com/hansonyu183/zagent/adapters/freehand"
	receiver "github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestReconcileOriginal(t *testing.T) {
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := postgres.Open("oit_channel", "dbname=channel")
	check(err)
	defer db.Close()
	platform, err := pgxpool.New(ctx, "")
	check(err)
	defer platform.Close()
	inbox, err := pgxpool.New(ctx, "dbname=inbox")
	check(err)
	defer inbox.Close()
	// Persist the real completion while reporting zero updated rows to the writer.
	_, err = inbox.Exec(ctx, freehand.Schema+`
 CREATE FUNCTION lost_ack() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
 UPDATE freehand_messages SET turn=NEW.turn,native_session=NEW.native_session,reply=NEW.reply
 WHERE ledger=OLD.ledger AND operator_id=OLD.operator_id AND message_id=OLD.message_id;
 RETURN NULL;
 END $$;
 CREATE TRIGGER lose BEFORE UPDATE ON freehand_messages FOR EACH ROW
 WHEN (pg_trigger_depth()=0) EXECUTE FUNCTION lost_ack();`)
	check(err)
	actor := identity.Actor{Ledger: "trial", Operator: "worker"}
	dir := &sourceOperatorDirectory{operator: identity.Operator{ID: actor.Operator, State: "A"}}
	deps := Dependencies{Authenticator: identity.NewAuthenticator(dir), SessionKey: bytes.Repeat([]byte{1}, 32)}
	session, err := (sessions{key: deps.SessionKey}).issue(actor)
	check(err)
	r := ServiceRequest(http.MethodPost, string(actor.Ledger), "/", nil)
	r.Header.Set("Authorization", "Bearer "+session.Token)
	r.Header.Set("X-CSRF-Token", session.CSRFToken)
	pub, key, err := ed25519.GenerateKey(nil)
	check(err)
	runs, reads := 0, 0
	target := receiver.Receiver{Platform: platform, MessageKey: pub,
		CheckSource: func(ctx context.Context, s freehand.Scope, op, id, cid string) error {
			if s != (freehand.Scope{Ledger: "trial", Operator: "worker", Agent: "alice"}) {
				t.Fatal("wrong scope")
			}
			if op == "read" {
				reads++
			}
			return deps.CheckEmployeeSource(ctx, db, actor, id, cid)
		},
		Inbox: freehand.Inbox{DB: inbox, Command: func(ctx context.Context, _ string) *exec.Cmd {
			runs++
			if runs > 1 {
				return nil
			}
			return exec.CommandContext(ctx, "sh", "-c", `read line
 echo '{"type":"session","session":"local"}'
 echo '{"type":"completed","session":"local","reply":"done","usage":{}}'`)
		}}}
	c := Channel{DB: db, MessageKey: key, Probe: func(ctx context.Context, a identity.Actor) (AgentEntry, error) {
		if a != actor {
			t.Fatal("wrong employee")
		}
		return channel.TestEntry[firstsend.Message, ChannelReceipt](&target), nil
	}}
	q := firstsend.Request{ClientRequestID: "one", Entry: "business", Text: "synthetic"}
	first, err := c.Dispatch(r, deps, q)
	check(err)
	if first.State != "completed" || first.Reply != "done" || reads != 1 {
		t.Fatal("lost completion", reads)
	}
	q.Entry = "chat"
	again, err := c.Dispatch(r, deps, q)
	check(err)
	if again != first || reads != 2 || runs != 1 {
		t.Fatal("retry did not read original")
	}
	q.ClientRequestID = "two"
	pending, err := c.Dispatch(r, deps, q)
	if !errors.Is(err, freehand.ErrUnknown) || pending.State != "" || pending.Reply != "" || reads != 3 || runs != 2 {
		t.Fatal("unknown must stay unresolved", err, reads, runs)
	}
}
