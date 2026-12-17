package ab_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/adapters/freehand/firstsend"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/tests/oit"
)

func history(t *testing.T, r firstsend.Receiver, batch []signed) {
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	service, err := oit.New(ctx, r.Platform, oittest.Server, nil, nil)
	check(err)
	login := oittest.LoginAs(t, "west", "worker")
	request := oit.Request{Agent: "buyer", Sessions: map[string]string{"west": login.Token}}
	r.Inbox.Current = func(ctx context.Context, _, _, _ string) (freehand.Scope, error) {
		who, err := service.Organization(ctx, request)
		if err != nil {
			return freehand.Scope{}, err
		}
		return freehandhost.ResolveSelf(ctx, r.Platform, who)
	}
	r.CheckSource = func(ctx context.Context, s freehand.Scope, purpose, id, cid string) error {
		current, err := r.Inbox.Current(ctx, purpose, id, cid)
		if err != nil || current != s {
			return oit.ErrDenied
		}
		return nil
	}
	var checked []string
	r.Inbox.CheckAB = func(ctx context.Context, s freehand.Scope, number string) error {
		checked = append(checked, number)
		return oit.CheckABReference(ctx, oit.Binding{Agent: s.Agent, Identity: oit.Identity{Ledger: s.Ledger, Operator: s.Operator}}, s.Ledger, number)
	}
	calls := 0
	r.Inbox.Command = func(ctx context.Context, agent string) *exec.Cmd {
		if agent != request.Agent {
			t.Fatal("unexpected target")
		}
		calls++
		return exec.CommandContext(ctx, "docker", "exec", "-i", os.Getenv("ZA40_INBOX_BOX"), "python", "/tmp/capture.py", "--history", "python", "-I", "/opt/freehand-runtime.py")
	}
	var old []freehand.HistoryCopy
	for _, m := range batch {
		check(r.DeliverPrepared(ctx, m.Message, m.Deliver))
		var msg freehand.Message
		check(json.Unmarshal(m.Message, &msg))
		c, err := r.Inbox.CopyAB(ctx, msg.MessageID, msg.ConversationID)
		check(err)
		old = append(old, c)
	}
	b, a := old[0], old[1]
	mixed, err := r.Inbox.SummarizeAB(ctx, b, a)
	check(err)
	_, err = r.Inbox.SummarizeAB(ctx, mixed)
	check(err)
	fmt.Println("held")
	var signal string
	if _, err := fmt.Scanln(&signal); err != nil || signal != "restricted" {
		t.Fatal("missing restriction")
	}
	checked = nil
	for _, c := range []freehand.HistoryCopy{a, mixed} {
		if _, err = r.Inbox.SummarizeAB(ctx, c); err == nil || calls != 4 {
			t.Fatal("revoked input reached command")
		}
	}
	_, err = r.Inbox.SummarizeAB(ctx, b)
	check(err)
	if calls != 5 || !slices.Equal(checked, []string{"AB-1", "AB-2", "AB-1", "AB-2"}) {
		t.Fatal("unexpected task or source checks", calls, checked)
	}
}
