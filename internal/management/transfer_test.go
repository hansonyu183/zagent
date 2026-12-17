package management

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/collaboration"
	"github.com/hansonyu183/zagent/internal/dispatch"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/recovery"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/tests/management/collabfixture"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTaskTransfer(t *testing.T) {
	ctx := context.Background()
	mode := os.Getenv("ZA57_MODE")
	if mode == "" || os.Getenv("ZA57_DATABASE") == "" {
		t.Skip("run tests/management/collaboration.sh transfer")
	}
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	t.Setenv("ZA39_DATABASE", os.Getenv("ZA57_DATABASE"))
	var key [32]byte
	_, err := rand.Read(key[:])
	check(err)
	oittest.CallerKey = hex.EncodeToString(key[:])
	check(oittest.Start())
	defer oittest.Stop()
	db, err := pgxpool.New(ctx, "dbname="+os.Getenv("ZA57_DATABASE"))
	check(err)
	defer db.Close()
	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, db, fn) }
	f := collabfixture.New(t, ctx, db)
	_, err = db.Exec(ctx, schema)
	check(err)
	t.Setenv("OIT_URL", oittest.Server)
	t.Setenv("OIT_ADMIN", "")
	var secret [24]byte
	_, err = rand.Read(secret[:])
	check(err)
	s := &service{db: db, password: hex.EncodeToString(secret[:]), sessions: map[string]session{}}
	// No listeners. Use real management authorization and transaction/audit handlers.
	var operationID string
	call := func(handler http.HandlerFunc, action, token string, input any, code int) []byte {
		t.Helper()
		body, e := json.Marshal(input)
		check(e)
		req := httptest.NewRequest("POST", "/"+action, bytes.NewReader(body))
		req.Pattern = "POST /" + action
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler(w, req)
		if w.Code != code {
			t.Fatalf("%s: got %d want %d", action, w.Code, code)
		}
		operationID = w.Header().Get("X-Operation-ID")
		return w.Body.Bytes()
	}
	login := func(operator, ledger, password string) string {
		var out struct{ Token string }
		check(json.Unmarshal(call(s.login, "sessions", "", map[string]string{"operator": operator, "ledger": ledger, "password": password}, 200), &out))
		return out.Token
	}
	admin := login("admin", "", s.password)
	var recipient, original string
	if mode != "signed" {
		recipient = login("worker", "trial", "abc123")
		original = login("manager", "trial", "abc123")
	}
	refs := []collaboration.BatchRef{f.Batch("bob", "first", "")}
	q := collaboration.TransferSpec{From: "bob", To: "alice"}
	check(db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&q.ID))
	transfer := s.protected(command(s, collaboration.Transfer))
	ref := refs[0]
	var prior scheduler.Batch
	check(db.QueryRow(ctx, `SELECT id,attempt FROM collaboration_batches
 WHERE agent=$1 AND plan=$2 AND occurrence=$3 AND clean_wait`, ref.Agent, ref.Plan, ref.Occurrence).Scan(&prior.ID, &prior.Attempt))
	if mode == "signed" {
		// Only a synthetic lease, with no external execution. Establish attempt 2
		// before asking for collaboration or moving the task.
		f.Run(ref.Agent, scheduler.Request{Action: "resume", ID: prior.ID, Attempt: prior.Attempt})
		active := f.Run(ref.Agent, scheduler.Request{Action: "claim"}).(scheduler.Batch)
		if active.ID != prior.ID || active.Attempt != prior.Attempt+1 {
			t.Fatal("wrong resumed attempt")
		}
		id, task := f.Ask("buyer", ref)
		q.Tasks = []string{task.TaskID}
		pub, sign := collabfixture.Signer(t)
		review := func(actor string) collaboration.Intent {
			choice := collaboration.Intent{Employee: f.Users[actor], RequestID: id, Action: "approved"}
			check(commit(func(tx pgx.Tx) error {
				var e error
				choice.Shown, e = collaboration.Review(ctx, tx, id, choice.Employee)
				return e
			}))
			return choice
		}
		apply := func(expected collaboration.Intent, proof string) error {
			return commit(func(tx pgx.Tx) error { return collaboration.ApplySignedIntent(ctx, tx, expected, pub, proof) })
		}
		before := review(q.From)
		proof := sign(before)
		// Prove the original signature is valid, without committing a decision.
		tx, err := db.Begin(ctx)
		check(err)
		defer tx.Rollback(ctx)
		check(collaboration.ApplySignedIntent(ctx, tx, before, pub, proof))
		check(tx.Rollback(ctx))
		call(transfer, "transfer", admin, q, 200)
		after := review(q.To)
		expected := before.Shown
		expected.Responder = q.To
		if before.Shown != task || after.Shown != expected {
			t.Fatal("unexpected display change")
		}
		for _, i := range []collaboration.Intent{before, after} {
			if err := apply(i, proof); !errors.Is(err, governance.Forbidden) {
				t.Fatal("accepted old signature", err)
			}
		}
		check(apply(after, sign(after)))
		var by string
		check(db.QueryRow(ctx, `SELECT r.decided_by FROM collaboration_requests r
 JOIN collaboration_current_tasks t ON t.id=r.task_id AND t.transfer_id=r.transfer_id
 WHERE r.id=$1 AND t.id=$2 AND t.transfer_id=$3 AND r.state='approved' AND t.paused`, id, task.TaskID, q.ID).Scan(&by))
		if by != q.To {
			t.Fatal("wrong approver")
		}
		var notices []dispatch.Execution
		check(dispatch.WithdrawAndNotify(ctx, db, q.From, task.TaskID, func(n dispatch.Execution) { notices = append(notices, n) }))
		want := dispatch.Execution{Task: task.TaskID, Agent: ref.Agent, Batch: active.ID, Attempt: active.Attempt}
		if len(notices) != 1 || notices[0] != want {
			t.Fatalf("wrong withdrawal notice: %+v", notices)
		}
		t.Log("old proof denied, recipient approved while paused, original attempt notified", active.Attempt)
		return
	}
	var parent string
	evidence := "existing-receipt"
	if mode == "withdraw" {
		root := f.Batch("bob", "parent", "")
		check(commit(func(tx pgx.Tx) error {
			task, e := collaboration.RegisterTask(ctx, tx, root)
			parent = task.ID
			return e
		}))
		evidence = ""
	}
	refs = append(refs, f.Batch("bob", "second", evidence))
	var ids, tasks []string
	for _, ref := range refs {
		if mode != "withdraw" {
			id, r := f.Ask("buyer", ref)
			ids = append(ids, id)
			tasks = append(tasks, r.TaskID)
			continue
		}
		check(commit(func(tx pgx.Tx) error {
			task, e := collaboration.RegisterChild(ctx, tx, parent, "bob", ref, nil)
			if e != nil {
				return e
			}
			id, e := collaboration.Ask(ctx, tx, "buyer", "bob", task.ID, f.Scope)
			ids = append(ids, id)
			tasks = append(tasks, task.ID)
			return e
		}))
	}

	n := 0
	switch mode {
	case "files":
	case "selected", "preflight":
		q.Tasks = tasks[:1]
		n = 1
	case "withdraw":
		q.Tasks = tasks
		n = 2
	case "all":
		q.All = true
		n = 2
	default:
		t.Fatal(mode)
	}

	preview := s.protected(command(s, collaboration.PreviewTransfer))
	call(preview, "preview", original, q, 403)
	reject := func(bad collaboration.TransferSpec, status int) {
		call(preview, "preview", admin, bad, status)
		call(transfer, "transfer", admin, bad, status)
	}
	if mode == "selected" {
		bad := q
		bad.To = "audit" // dedicated Agent
		reject(bad, 403)
		bad = q
		bad.Tasks = []string{tasks[0], tasks[0]}
		reject(bad, 409)
	}
	var plan collaboration.TransferPreview
	check(json.Unmarshal(call(preview, "preview", admin, q, 200), &plan))
	if plan.Committed {
		t.Fatal("fresh preview reported as committed")
	}
	review := transferReview{Spec: q, PreviewID: operationID}
	// Test wiring stops at the existing environment backup. It never
	// treats its success as evidence of a collaboration backup.
	var failure error
	recheck := s.protected(command(s, func(ctx context.Context, tx pgx.Tx, input transferReview) (any, error) {
		current, e := checkTransfer(ctx, tx, input)
		if e != nil || current.Committed {
			return current, e
		}
		_, failure = s.backup.Run(ctx, "handover", recovery.Request{Agent: input.Spec.From})
		return nil, failure
	}))
	if mode == "preflight" {
		root := t.TempDir()
		s.backup = &recovery.Service{DB: db, Socket: filepath.Join(root, "missing.sock"), Image: "isolated",
			Config: recovery.Config{Targets: []recovery.Target{{Repo: filepath.Join(root, "vault"), PasswordFile: filepath.Join(root, "key")}}}}
		check(s.backup.Setup(ctx))
		audit, e := s.read(ctx, review.PreviewID)
		check(e)
		if len(audit.Status) != len("preview=")+64 {
			t.Fatal("missing preview digest")
		}
		call(recheck, "check", original, review, 403)
		other := review
		check(db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&other.Spec.ID))
		call(recheck, "check", admin, other, 409)
		var pending string
		check(commit(func(tx pgx.Tx) error {
			var e error
			pending, e = collaboration.Ask(ctx, tx, "buyer", "bob", tasks[0], f.Scope)
			return e
		}))
		call(recheck, "check", admin, review, 409)
		check(commit(func(tx pgx.Tx) error { return collaboration.Cancel(ctx, tx, pending, "buyer") }))
		// Exercise the real handover capture failure with a missing private socket.
		call(recheck, "check", admin, review, 503)
		if !errors.Is(failure, recovery.Conflict) {
			t.Fatal("expected unavailable source environment", failure)
		}
		check(db.QueryRow(ctx, `SELECT 1 FROM management_operations WHERE id=$1 AND code=503 AND action='POST /check'
 AND NOT EXISTS(SELECT FROM recovery_log)`, operationID).Scan(nil))
		t.Log("preview bound to ID and pending set, unavailable handover audited without receipt")
	}
	check(db.QueryRow(ctx, `SELECT 1 WHERE NOT EXISTS (SELECT FROM collaboration_transfers)
 AND (SELECT count(*) FROM collaboration_current_tasks WHERE id=ANY($1::uuid[]) AND owner='bob'
      AND NOT paused AND transfer_id IS NULL)=2
 AND (SELECT count(*) FROM collaboration_requests WHERE id=ANY($2::uuid[]) AND responder='bob'
      AND state='pending' AND transfer_id IS NULL)=2`, tasks, ids).Scan(nil))
	if mode == "preflight" {
		return
	}
	call(transfer, "transfer", original, q, 403)
	var receipt collaboration.TransferPreview
	if mode == "selected" {
		// Hold the authorized transaction open until a second connection
		// is waiting on it. The preview must see the committed receipt.
		bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		done := make(chan error, 1)
		inFlight := func(ctx context.Context, tx pgx.Tx, spec collaboration.TransferSpec) (any, error) {
			out, e := collaboration.Transfer(ctx, tx, spec)
			if e != nil {
				return nil, e
			}
			reader, e := db.Begin(bounded)
			if e != nil {
				return nil, e
			}
			pid := reader.Conn().PgConn().PID()
			go func() {
				defer reader.Rollback(ctx)
				v, err := collaboration.PreviewTransfer(bounded, reader, spec)
				if err == nil {
					receipt = *v.(*collaboration.TransferPreview)
				}
				done <- err
			}()
			for {
				var blocked bool
				e = tx.QueryRow(bounded, "SELECT pg_backend_pid()=ANY(pg_blocking_pids($1))", pid).Scan(&blocked)
				if e != nil || blocked {
					return out, e
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		call(s.protected(command(s, inFlight)), "transfer", admin, q, 200)
		check(<-done)
	} else {
		call(transfer, "transfer", admin, q, 200) // discard receipt after commit
	}
	db.Reset()
	var manifest collaboration.Manifest
	check(json.Unmarshal(call(transfer, "transfer", admin, q, 200), &manifest))
	if len(manifest.Tasks) != n || len(manifest.Pending) != n {
		t.Fatal("wrong manifest")
	}
	if !slices.Equal(plan.Tasks, manifest.Tasks) || !slices.Equal(plan.Pending, manifest.Pending) {
		t.Fatal("preview and actual IDs differ")
	}
	if mode == "selected" {
		if !receipt.Committed || !slices.Equal(receipt.Tasks, manifest.Tasks) || !slices.Equal(receipt.Pending, manifest.Pending) {
			t.Fatal("committed manifest shown as new work")
		}
		// Existing low-level fixture committed independently. Resume only by
		// checking its original preview against the durable receipt.
		var replay collaboration.TransferPreview
		check(json.Unmarshal(call(recheck, "check", admin, review, 200), &replay))
		if !replay.Committed || !slices.Equal(replay.Tasks, manifest.Tasks) || !slices.Equal(replay.Pending, manifest.Pending) {
			t.Fatal("wrong replay")
		}
		check(db.QueryRow(ctx, `SELECT 1 FROM management_operations WHERE id=$1 AND code=200 AND action='POST /check'
 AND status=replace((SELECT status FROM management_operations WHERE id=$2),'preview=','committed=')
 AND (SELECT count(*) FROM collaboration_transfers)=1`, operationID, review.PreviewID).Scan(nil))
		t.Log("original preview matched the single committed receipt after reconnect")
		changed := q
		changed.Tasks = tasks[1:]
		reject(changed, 409)
		check(db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&changed.ID))
		changed.Tasks = tasks
		reject(changed, 409) // stale ownership, no partial transfer
	}
	verify := func(i int, owner string, paused bool) {
		t.Helper()
		check(commit(func(tx pgx.Tx) error {
			task, e := collaboration.CurrentTask(ctx, tx, refs[i])
			if e != nil {
				return e
			}
			if task.ID != tasks[i] || task.Owner != owner || task.Paused != paused {
				t.Fatal("wrong task binding")
			}
			return nil
		}))
	}
	for i, id := range ids {
		owner, other := "bob", "alice"
		if i < n {
			owner, other = other, owner
			if !slices.Contains(manifest.Tasks, tasks[i]) || !slices.Contains(manifest.Pending, id) {
				t.Fatal("changed IDs")
			}
		}
		verify(i, owner, i < n)
		check(commit(func(tx pgx.Tx) error {
			if _, e := collaboration.Review(ctx, tx, id, f.Users[other]); !errors.Is(e, governance.Forbidden) {
				t.Fatal("wrong reviewer")
			}
			if e := collaboration.Decide(ctx, tx, id, f.Users[other], "approved"); !errors.Is(e, governance.Forbidden) {
				t.Fatal("wrong approver")
			}
			r, e := collaboration.Review(ctx, tx, id, f.Users[owner])
			if e != nil {
				return e
			}
			if r.TaskID != tasks[i] || r.Responder != owner {
				t.Fatal("approval mapping lost")
			}
			return nil
		}))
	}
	t.Log(mode, n, "preview matched transferred tasks and pending requests, original IDs preserved")
	if n == 0 {
		return
	}
	accept := acceptance{Transfer: q.ID, Task: tasks[0]}
	call(s.confirmTransfer, "accept", original, accept, 403)
	check(commit(func(tx pgx.Tx) error { return collaboration.Decide(ctx, tx, ids[0], f.Users["alice"], "approved") }))
	verify(0, "alice", true)
	if q.All {
		call(s.confirmTransfer, "accept", recipient, acceptance{Transfer: q.ID, Task: tasks[1]}, 403)
		verify(1, "alice", true)
		check(commit(func(tx pgx.Tx) error {
			_, e := governance.SaveTemplate(ctx, tx, governance.Template{Name: "schedule", Rules: map[string]string{"tool:scheduler": "deny"}})
			return e
		}))
		call(s.confirmTransfer, "accept", recipient, accept, 403)
		verify(0, "alice", true)
		return
	}
	lock := func(id string, b scheduler.Batch, want error) {
		t.Helper()
		err := commit(func(tx pgx.Tx) error {
			return collaboration.LockAcceptedTransfer(ctx, tx, id, tasks[0], q.To, b.ID, b.Attempt)
		})
		if !errors.Is(err, want) {
			t.Fatalf("transfer lock: got %v, want %v", err, want)
		}
	}
	lock(q.ID, prior, governance.Forbidden)
	call(s.confirmTransfer, "accept", recipient, accept, 200)
	call(s.confirmTransfer, "accept", recipient, accept, 403)
	call(transfer, "transfer", admin, q, 200)
	verify(0, "alice", false)
	lock(q.ID, prior, nil)
	lock(q.ID, scheduler.Batch{ID: prior.ID, Attempt: prior.Attempt + 1}, governance.Forbidden)
	if mode == "selected" {
		// Return to the same recipient and checkpoint under a different transfer.
		next := q
		for _, token := range []string{original, recipient} {
			next.From, next.To = next.To, next.From
			check(db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&next.ID))
			call(transfer, "transfer", admin, next, 200)
			call(s.confirmTransfer, "accept", token, acceptance{Transfer: next.ID, Task: tasks[0]}, 200)
		}
		lock(q.ID, prior, governance.Forbidden)
		check(commit(func(tx pgx.Tx) error {
			if e := collaboration.LockAcceptedTransfer(ctx, tx, next.ID, tasks[0], q.To, prior.ID, prior.Attempt); e != nil {
				return e
			}
			// A concurrent transfer or withdrawal needs this exclusive task lock.
			if e := db.QueryRow(ctx, "SELECT 1 FROM collaboration_tasks WHERE id=$1 FOR UPDATE SKIP LOCKED", tasks[0]).Scan(nil); e != pgx.ErrNoRows {
				t.Fatal("accepted task not pinned", e)
			}
			return nil
		}))
		t.Log("same owner and attempt, only newest acceptance admitted and locked")
		return
	}

	// Block only scheduler cancellation. Both child batches are still waiting
	// when the authority has committed withdrawal.
	gate, err := db.Begin(ctx)
	check(err)
	bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
	done := make(chan error, 1)
	defer cancel()
	defer gate.Rollback(ctx)
	_, err = gate.Exec(ctx, "SELECT FROM scheduler_agents WHERE agent='bob' FOR UPDATE")
	check(err)
	go func() { done <- dispatch.Withdraw(bounded, db, "bob", parent) }()
	for {
		var stopped bool
		check(db.QueryRow(bounded, "SELECT withdrawn_at IS NOT NULL FROM collaboration_tasks WHERE id=$1", parent).Scan(&stopped))
		if stopped {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	lock(q.ID, prior, governance.Forbidden)
	t.Log("withdrawal fenced accepted transfer before queue cancellation")
	call(s.confirmTransfer, "accept", recipient, acceptance{Transfer: q.ID, Task: tasks[1]}, 403)
	call(transfer, "transfer", admin, q, 200)
	check(commit(func(tx pgx.Tx) error {
		for _, ref := range refs {
			if _, e := collaboration.LockTask(ctx, tx, ref); !errors.Is(e, governance.Forbidden) {
				t.Fatal("withdrawn child admitted")
			}
		}
		for _, actor := range []string{"bob", "alice"} {
			if e := collaboration.Decide(ctx, tx, ids[1], f.Users[actor], "approved"); !errors.Is(e, governance.Forbidden) {
				t.Fatal("approval restored")
			}
		}
		if _, e := collaboration.Approved(ctx, tx, ids[0], tasks[0], "alice"); !errors.Is(e, governance.Forbidden) {
			t.Fatal("release restored")
		}
		return nil
	}))
	check(gate.Rollback(ctx))
	check(<-done)
	call(transfer, "transfer", admin, q, 200)
	var stopped int
	check(db.QueryRow(ctx, `SELECT count(*) FROM collaboration_tasks t JOIN scheduler_batches b ON b.id=t.batch_id
 JOIN collaboration_requests r ON r.task_id=t.id
 WHERE t.parent_id=$1 AND t.owner='alice' AND r.responder='alice' AND b.state='cancelled'
 AND ((r.id=$2 AND r.state='revoked' AND t.accepted_at IS NOT NULL)
 OR (r.id=$3 AND r.state='cancelled' AND t.accepted_at IS NULL))`, parent, ids[0], ids[1]).Scan(&stopped))
	if stopped != 2 {
		t.Fatal("lost withdrawal after transfer replay")
	}
}
