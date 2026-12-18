package freehandhost_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/management"
	"github.com/hansonyu183/zagent/internal/memory"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The isolated acceptance program supplies both databases, the sandbox and
// the docker socket: ZA44_PRIVATE, ZA44_PLATFORM, ZA44_BOX, ZAGENT_SOCKET,
// ZA44_ADMIN_PASSWORD and ZA44_PHASE in {directive,sync,admin}.
func harness(t *testing.T) (context.Context, *pgxpool.Pool, *pgxpool.Pool) {
	t.Helper()
	if os.Getenv("ZA44_PHASE") == "" {
		t.Skip("run tests.memory.acceptance")
	}
	ctx := context.Background()
	private, err := pgxpool.New(ctx, os.Getenv("ZA44_PRIVATE"))
	if err != nil {
		t.Fatal(err)
	}
	platform, err := pgxpool.New(ctx, os.Getenv("ZA44_PLATFORM"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { private.Close(); platform.Close() })
	if _, err := private.Exec(ctx, freehand.Schema); err != nil {
		t.Fatal(err)
	}
	if _, err := platform.Exec(ctx, memory.Schema); err != nil {
		t.Fatal(err)
	}
	if _, err := platform.Exec(ctx, governance.Schema); err != nil {
		t.Fatal(err)
	}
	return ctx, private, platform
}

func deniedSources() map[string]bool {
	out := map[string]bool{}
	for _, item := range strings.Split(os.Getenv("ZA44_DENY_AB"), ",") {
		if item = strings.TrimSpace(item); item != "" {
			out[item] = true
		}
	}
	return out
}

func inboxFor(t *testing.T, private *pgxpool.Pool, platform *pgxpool.Pool, agent string) freehand.Inbox {
	t.Helper()
	box := os.Getenv("ZA44_BOX")
	deny := deniedSources()
	b := freehand.Inbox{DB: private}
	b.Current = func(context.Context, string, string, string) (freehand.Scope, error) {
		return freehand.Scope{Ledger: "trial", Operator: "worker", Agent: agent}, nil
	}
	b.Command = func(ctx context.Context, _ string) *exec.Cmd {
		return exec.CommandContext(ctx, "docker", "exec", "-i", box, "python", "-I", "/opt/freehand-runtime.py")
	}
	checkAB := func(_ context.Context, _ freehand.Scope, number string) error {
		if deny[number] {
			return memory.Forbidden
		}
		return nil
	}
	checkPayables := func(context.Context, freehand.Scope) error {
		if deny["pay"] {
			return memory.Forbidden
		}
		return nil
	}
	b.CheckAB = checkAB
	b.CheckPayables = checkPayables
	b.FilterMemory = func(ctx context.Context, s freehand.Scope, refs []freehand.MemoryRef) ([]freehand.MemoryRef, error) {
		return memory.Store{DB: platform}.Filter(ctx, s, checkAB, checkPayables, refs)
	}
	return b
}

func deliver(t *testing.T, b freehand.Inbox, m freehand.Message) {
	t.Helper()
	if err := b.Deliver(context.Background(), m); err != nil {
		t.Fatalf("deliver %s: %v", m.MessageID, err)
	}
}

func readReply(t *testing.T, b freehand.Inbox, id, conversation string) string {
	t.Helper()
	reply, err := b.Read(context.Background(), id, conversation)
	if err != nil {
		t.Fatalf("read %s: %v", id, err)
	}
	return reply
}

func TestMemoryDirective(t *testing.T) {
	ctx, private, platform := harness(t)
	if os.Getenv("ZA44_PHASE") != "directive" {
		t.Skip("phase directive")
	}
	b := inboxFor(t, private, platform, "alice")
	doc := &freehand.Document{Ledger: "trial", Type: "AB", Number: "AB-9"}
	turns := []freehand.Message{
		{Entry: "chat", MessageID: "r1", ConversationID: "c1", Text: "记住 供应商 A 月底对账"},
		{Entry: "chat", MessageID: "r2", ConversationID: "c1", Text: "记住 共享密钥： abc12345"},
		{Entry: "business", MessageID: "r3", ConversationID: "c1", Text: "记住 AB9 的金额待财务复核", Context: freehand.References{Document: doc}},
		{Entry: "chat", MessageID: "r4", ConversationID: "c1", Text: "查记忆 供应商"},
		{Entry: "chat", MessageID: "r5", ConversationID: "c1", Text: "改记忆 m2 AB9 金额已复核"},
		{Entry: "chat", MessageID: "r6", ConversationID: "c1", Text: "忘记 m1"},
		{Entry: "chat", MessageID: "r7", ConversationID: "c1", Text: "查记忆"},
	}
	want := []string{
		"已记住（编号 m1）。",
		"内容疑似包含凭证或密钥，已拒绝。",
		"已记住（编号 m2）。",
		"m1 供应商 A 月底对账",
		"已修改 m2。",
		"已忘记 m1。",
		"m2 AB9 金额已复核",
	}
	for i, m := range turns {
		deliver(t, b, m)
		if got := readReply(t, b, m.MessageID, m.ConversationID); got != want[i] {
			t.Fatalf("turn %s: got %q want %q", m.MessageID, got, want[i])
		}
	}
	var rows []string
	rowsIn, err := private.Query(ctx, `SELECT message_id||'|'||kind||'|'||coalesce(memory_id,'')
 FROM freehand_messages ORDER BY turn`)
	if err != nil {
		t.Fatal(err)
	}
	for rowsIn.Next() {
		var line string
		if err := rowsIn.Scan(&line); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, line)
	}
	rowsIn.Close()
	wantRows := strings.Join([]string{
		"r1|directive|m1", "r2|directive|", "r3|directive|m2",
		"r4|directive|", "r5|directive|m2", "r6|directive|m1", "r7|directive|",
	}, "\n")
	if strings.Join(rows, "\n") != wantRows {
		t.Fatalf("unexpected turns:\n%s", strings.Join(rows, "\n"))
	}
	// An unknown directive never reaches the sandbox as a directive: it is
	// model chat. A missing-id mutation reports absence, not success.
	bad := freehand.Message{Entry: "chat", MessageID: "r8", ConversationID: "c1", Text: "忘记 m99"}
	deliver(t, b, bad)
	if got := readReply(t, b, "r8", "c1"); got != "没有匹配的记忆。" {
		t.Fatalf("missing forget: %q", got)
	}
	if got := readReply(t, b, "r1", "c1"); got != "已记住（编号 m1）。" {
		t.Fatalf("r1 unreadable: %q", got)
	}
	fmt.Println("directive turns verified")
}

func TestMemorySync(t *testing.T) {
	ctx, private, platform := harness(t)
	if os.Getenv("ZA44_PHASE") != "sync" {
		t.Skip("phase sync")
	}
	deny := deniedSources()
	syncer := freehandhost.Syncer{
		Platform: platform,
		Private:  private,
		Socket:   os.Getenv("ZAGENT_SOCKET"),
		CheckAB: func(_ context.Context, _ freehand.Scope, number string) error {
			if deny[number] {
				return memory.Forbidden
			}
			return nil
		},
		CheckPayables: func(context.Context, freehand.Scope) error {
			if deny["pay"] {
				return memory.Forbidden
			}
			return nil
		},
	}
	stats, err := syncer.Sync(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("sync stats: %+v", stats)
	var content string
	var revision int
	var sealed, deleted bool
	var ledger, operator, messageID, sources string
	var turn int64
	err = platform.QueryRow(ctx, `SELECT content,revision,sealed,deleted,ledger,operator_id,message_id,sources::text,turn
 FROM memory_entries WHERE agent='alice' AND id='m2'`).Scan(&content, &revision, &sealed, &deleted, &ledger, &operator, &messageID, &sources, &turn)
	if err != nil {
		t.Fatal(err)
	}
	if content != "AB9 金额已复核" || revision != 2 || deleted || sealed != deny["AB-9"] {
		t.Fatalf("bad mirror row: %q rev=%d sealed=%v deleted=%v deny=%v", content, revision, sealed, deleted, deny)
	}
	if ledger != "trial" || operator != "worker" || messageID != "r3" || turn != 3 {
		t.Fatalf("provenance lost: %s %s %s turn=%d", ledger, operator, messageID, turn)
	}
	if !strings.Contains(sources, "AB-9") {
		t.Fatalf("sources lost: %s", sources)
	}
	var history int
	if err := platform.QueryRow(ctx, `SELECT count(*) FROM memory_history WHERE agent='alice' AND id='m2'`).Scan(&history); err != nil || history != 1 {
		t.Fatalf("history missing: %d %v", history, err)
	}
	var m1Deleted bool
	if err := platform.QueryRow(ctx, `SELECT deleted FROM memory_entries WHERE agent='alice' AND id='m1'`).Scan(&m1Deleted); err != nil || !m1Deleted {
		t.Fatalf("delete not propagated: %v %v", m1Deleted, err)
	}
	if len(deny) > 0 {
		// After revocation the entry seals and the sandbox store is written
		// back; a fresh search returns nothing persisted under this scope.
		if !sealed {
			var nowSealed bool
			if err := platform.QueryRow(ctx, `SELECT sealed FROM memory_entries WHERE agent='alice' AND id='m2'`).Scan(&nowSealed); err != nil || !nowSealed {
				t.Fatalf("revoked source not sealed: %v %v", nowSealed, err)
			}
		}
		out, err := exec.CommandContext(ctx, "docker", "exec", os.Getenv("ZA44_BOX"),
			"python", "-I", "/opt/freehand-memory.py", "search").Output()
		if err != nil {
			t.Fatal(err)
		}
		var rendered struct {
			Reply   string `json:"reply"`
			Entries []any  `json:"entries"`
		}
		if err := json.Unmarshal(out, &rendered); err != nil {
			t.Fatal(err)
		}
		if len(rendered.Entries) != 0 || rendered.Reply != "没有匹配的记忆。" {
			t.Fatalf("sealed entry leaked into sandbox search: %s", rendered.Reply)
		}
		b := inboxFor(t, private, platform, "alice")
		m := freehand.Message{Entry: "chat", MessageID: "r9", ConversationID: "c2", Text: "查记忆"}
		deliver(t, b, m)
		if got := readReply(t, b, "r9", "c2"); got != "没有匹配的记忆。" {
			t.Fatalf("revoked entry returned: %q", got)
		}
		// The revoked content must not come back through the admin mirror.
		entries, err := memory.Store{DB: platform}.List(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.ID == "m2" || strings.Contains(e.Content, "AB9") {
				t.Fatalf("sealed entry visible in admin listing: %+v", e)
			}
		}
		fmt.Println("revocation sealed mirror, sandbox store and search replies")
	}
}

func TestMemoryAdmin(t *testing.T) {
	ctx, _, platform := harness(t)
	if os.Getenv("ZA44_PHASE") != "admin" {
		t.Skip("phase admin")
	}
	password := os.Getenv("ZA44_ADMIN_PASSWORD")
	mux := http.NewServeMux()
	if err := management.Register(mux, platform, password); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	login := func(t *testing.T, body map[string]string) (int, string) {
		t.Helper()
		data, _ := json.Marshal(body)
		res, err := http.Post(server.URL+"/sessions", "application/json", strings.NewReader(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct {
			Token string `json:"token"`
		}
		if res.StatusCode == 200 {
			if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
				t.Fatal(err)
			}
		}
		return res.StatusCode, out.Token
	}
	get := func(t *testing.T, token, path string) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode == 200 {
			var out struct {
				Entries []memory.Entry `json:"entries"`
			}
			if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
				t.Fatal(err)
			}
			for _, e := range out.Entries {
				if e.Sealed || e.Deleted {
					t.Fatalf("hidden entry served to admin: %+v", e)
				}
			}
			fmt.Printf("admin view entries: %d\n", len(out.Entries))
		}
		return res.StatusCode
	}
	code, _ := login(t, map[string]string{"operator": "admin", "password": "wrong"})
	if code != 401 {
		t.Fatalf("bad password accepted: %d", code)
	}
	code, token := login(t, map[string]string{"operator": "admin", "password": password})
	if code != 200 {
		t.Fatalf("admin login: %d", code)
	}
	if got := get(t, token, "/memory"); got != 200 {
		t.Fatalf("admin memory view: %d", got)
	}
	if got := get(t, token, "/memory?agent=alice&q=AB9"); got != 200 {
		t.Fatalf("admin search: %d", got)
	}
	if got := get(t, "", "/memory"); got != 401 {
		t.Fatalf("anonymous memory view: %d", got)
	}
	fmt.Println("admin view verified")
}
