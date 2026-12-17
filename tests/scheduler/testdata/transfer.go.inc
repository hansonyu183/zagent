queue := scheduler.Queue{DB: db}
key := scheduler.Transfer{Agent: ref.Agent, Plan: ref.Plan, Occurrence: ref.Occurrence, TaskID: tasks[0], TransferID: q.ID, BatchID: prior.ID, Attempt: prior.Attempt}
release := func() error { return queue.ResumeTransfer(ctx, q.To, key, collaboration.LockAcceptedTransfer) }
if !errors.Is(release(), governance.Forbidden) {
	t.Fatal("obsolete acceptance")
}
key.TransferID = next.ID
send := func(agent string, r scheduler.Request, want int) any {
	t.Helper()
	raw, e := json.Marshal(r)
	check(e)
	reply := queue.Handle(ctx, agent, r.Action == "resume" || r.Action == "signal" || r.Action == "tick", raw)
	if reply.Code != want {
		t.Fatalf("%s %s: %d want %d", agent, r.Action, reply.Code, want)
	}
	return reply.Data
}
resume := scheduler.Request{Action: "resume", ID: prior.ID, Attempt: prior.Attempt}
// Corrupt only the disposable marker with another live task still owned by bob.
mark := func(id string) {
	_, e := db.Exec(ctx, "UPDATE scheduler_batches SET collaboration_id=$1 WHERE id=$2", id, prior.ID)
	check(e)
}
mark(tasks[1])
send(q.From, resume, 403)
mark(tasks[0])
send(q.From, resume, 403)
send(q.To, resume, 409)
send(q.From, scheduler.Request{Action: "cancel", ID: prior.ID}, 403)
send(q.From, scheduler.Request{Action: "cancel", Plan: ref.Plan}, 403)
rules := func(value string) {
	check(commit(func(tx pgx.Tx) error {
		_, e := governance.SaveTemplate(ctx, tx, governance.Template{Name: "schedule", Rules: map[string]string{"tool:scheduler": value}})
		return e
	}))
}
rules("deny")
if !errors.Is(release(), governance.Forbidden) {
	t.Fatal("revoked release")
}
rules("allow")
check(release())
if release() == nil {
	t.Fatal("repeated release")
}
send(q.From, resume, 409)
send(q.From, scheduler.Request{Action: "cancel", ID: prior.ID}, 409)
send(q.From, scheduler.Request{Action: "cancel", Plan: ref.Plan}, 403)
send(q.From, scheduler.Request{Action: "signal", Kind: "event", Plan: ref.Plan, Event: ref.Occurrence}, 409)
claim := scheduler.Request{Action: "claim"}
if send(q.From, claim, 200) != nil {
	t.Fatal("source claimed")
}
rules("deny")
send(q.To, claim, 403)
rules("allow")
if send(q.To, scheduler.Request{Action: "tick"}, 200) != true {
	t.Fatal("receiver not woken")
}
b := send(q.To, claim, 200).(scheduler.Batch)
if b.ID != prior.ID || b.Attempt != prior.Attempt+1 || b.State != "running" {
	t.Fatal(b)
}
done := scheduler.Request{Action: "done", ID: b.ID, Attempt: b.Attempt}
send(q.From, done, 409)
send(q.To, done, 200)
if release() == nil || send(q.To, claim, 200) != nil {
	t.Fatal("duplicate execution")
}
check(db.QueryRow(ctx, `SELECT 1 FROM scheduler_batches WHERE id=$1 AND executor=$2 AND execution_transfer=$3
 AND collaboration_id=$4 AND state='done' AND attempt=$5`, b.ID, q.To, next.ID, key.TaskID, b.Attempt).Scan(nil))
// A second real waiting batch already has evidence. Leave it untouched.
other := q
other.Tasks = tasks[1:]
check(db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&other.ID))
call(transfer, "transfer", admin, other, 200)
call(s.confirmTransfer, "accept", recipient, acceptance{Transfer: other.ID, Task: tasks[1]}, 403)
key.TransferID, key.TaskID, key.Occurrence = other.ID, tasks[1], refs[1].Occurrence
check(db.QueryRow(ctx, "SELECT id,attempt FROM scheduler_batches WHERE collaboration_id=$1 AND evidence=$2", key.TaskID, evidence).Scan(&key.BatchID, &key.Attempt))
if !errors.Is(release(), governance.Forbidden) {
	t.Fatal("existing result released")
}
check(db.QueryRow(ctx, "SELECT 1 FROM scheduler_batches WHERE id=$1 AND state='waiting' AND executor IS NULL AND evidence=$2", key.BatchID, evidence).Scan(nil))
t.Log("transferred batch completed once", b.ID, b.Attempt)
