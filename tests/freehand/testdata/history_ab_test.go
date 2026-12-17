package ab_test

import (
	"bytes"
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
	"github.com/jackc/pgx/v5"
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
	owner := func(ctx context.Context) (freehand.Scope, error) {
		who, err := service.Organization(ctx, request)
		if err != nil {
			return freehand.Scope{}, err
		}
		return freehandhost.ResolveSelf(ctx, r.Platform, who)
	}
	r.Inbox.Current = func(ctx context.Context, _, _, _ string) (freehand.Scope, error) { return owner(ctx) }
	r.CheckSource = func(ctx context.Context, s freehand.Scope, _, _, _ string) error {
		current, err := owner(ctx)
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
	for _, m := range batch {
		check(r.DeliverPrepared(ctx, m.Message, m.Deliver))
	}
	s, err := owner(ctx)
	check(err)
	sessions, err := r.Inbox.HistorySessions(ctx, s)
	check(err)
	sessionIDs, err := json.Marshal(sessions)
	check(err)
	collect := exec.CommandContext(ctx, "python3", "-B", "-m", "tests.freehand.history_inbox", s.Ledger, s.Operator, s.Agent)
	collect.Stdin = bytes.NewReader(sessionIDs)
	collect.Dir = os.Getenv("ZA44_ROOT")
	collect.Stderr = os.Stderr
	check(collect.Run())

	// A legacy row with identical text must not become a second usable hit.
	_, err = r.Inbox.DB.Exec(ctx, `INSERT INTO turns(agent,sid,body)
        SELECT agent,'legacy',body FROM turns WHERE words @@ plainto_tsquery('simple','green')`)
	check(err)
	search := func(term string) (freehand.HistoryCopy, error) {
		scope, err := owner(ctx)
		if err != nil {
			return freehand.HistoryCopy{}, err
		}
		// Keep the index text private. Only a currently authorized original reply can leave the lookup.
		rows, err := r.Inbox.DB.Query(ctx, `SELECT x.message_id,x.conversation
          FROM turns t JOIN turn_sources x USING(agent,sid,n)
          JOIN freehand_messages m ON (m.ledger,m.operator_id,m.agent,m.message_id,m.conversation,m.native_session,m.turn)
            =(x.ledger,x.operator_id,x.agent,x.message_id,x.conversation,x.sid,x.n)
          WHERE (x.ledger,x.operator_id,x.agent)=($1,$2,$3)
            AND t.words @@ plainto_tsquery('simple',$4)`, scope.Ledger, scope.Operator, scope.Agent, term)
		if err != nil {
			return freehand.HistoryCopy{}, err
		}
		type hit struct{ ID, Conversation string }
		ref, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[hit])
		if err != nil {
			return freehand.HistoryCopy{}, err
		}
		return r.Inbox.CopyAB(ctx, ref.ID, ref.Conversation)
	}
	b, err := search("green")
	check(err)
	a, err := search("followup")
	check(err)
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
		if _, err = r.Inbox.SummarizeAB(ctx, c); err == nil || calls != 5 {
			t.Fatal("revoked input reached command")
		}
	}
	if _, err = search("followup"); err == nil {
		t.Fatal("revoked search hit authorized")
	}
	retained, err := search("green")
	check(err)
	_, err = r.Inbox.SummarizeAB(ctx, retained)
	check(err)
	if calls != 6 || !slices.Equal(checked, []string{"AB-1", "AB-2", "AB-1", "AB-1", "AB-2", "AB-2"}) {
		t.Fatal("unexpected task or source checks", calls, checked)
	}
}
