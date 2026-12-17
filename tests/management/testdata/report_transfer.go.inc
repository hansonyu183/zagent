	recipient := login("peer", "east", "abc123")
	// One clean waiting point and one running task from the same original plan.
	clean := attach(root, "manager", "lead", "clean", true)
	waiting := take(clean)
	run(waiting.Agent, scheduler.Request{Action: "wait", ID: waiting.Batch, Attempt: waiting.Attempt})
	lead := attach(root, "manager", "lead", "active", true)
	mid := take(lead)
	child := take(attach(lead, "lead", "worker", "source", true))
	received := send(child, mid, readOwn(), true)
	summaryOnly := summary{Amount: received.Amount}
	send(mid, top, summaryOnly, true)
	finish(child)
	late := take(attach(clean, "lead", "worker", "late", true))
	value := readOwn()
	send(late, waiting, value, true)

	spec := collaboration.TransferSpec{From: mid.Agent, To: agents["peer"], Tasks: []string{mid.Task, waiting.Task}}
	check(db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&spec.ID))
	call(s.protected(command(s, collaboration.Transfer)), "transfer", admin, spec, 200)
	// Still on the same live lease, but neither side may use the old edge.
	send(late, waiting, value, false)
	send(mid, top, summaryOnly, false)
	borrowed := mid
	borrowed.Agent = spec.To
	send(borrowed, top, summaryOnly, false)
	call(s.confirmTransfer, "accept", recipient, acceptance{Transfer: spec.ID, Task: mid.Task}, 403)
	call(s.confirmTransfer, "accept", recipient, acceptance{Transfer: spec.ID, Task: waiting.Task}, 200)
	check(db.QueryRow(ctx, `SELECT 1 FROM collaboration_current_tasks w
 JOIN collaboration_current_tasks a ON a.transfer_id=w.transfer_id AND a.owner=w.owner
 JOIN scheduler_batches b ON b.id=a.batch_id
 WHERE w.id=$1 AND a.id=$2 AND w.owner=$3 AND NOT w.paused AND a.paused
 AND b.state='running' AND b.attempt=$4 AND b.expires>clock_timestamp()`, waiting.Task, mid.Task, spec.To, mid.Attempt).Scan(nil))
	if err := commit(func(tx pgx.Tx) error { return scheduler.Allowed(ctx, tx, spec.To, read) }); !errors.Is(err, governance.Forbidden) {
		t.Fatal("recipient acquired platform access", err)
	}
	current := oittest.LoginAs(t, "east", "peer")
	if rows, err := receipts("peer", current.Token); !errors.Is(err, oit.ErrDenied) || len(rows) != 0 {
		t.Fatal("recipient acquired source access", err)
	}
	// Exercise both sides of the current #120 contract, with the original attempt.
	raw, err := json.Marshal(scheduler.Request{Action: "resume", ID: waiting.Batch, Attempt: waiting.Attempt})
	check(err)
	oldCode := queue.Handle(ctx, spec.From, true, raw).Code
	newCode := queue.Handle(ctx, spec.To, true, raw).Code
	if oldCode != 403 || newCode != 409 || run(spec.To, scheduler.Request{Action: "claim"}) != nil {
		t.Fatalf("unexpected resume contract: original=%d recipient=%d", oldCode, newCode)
	}
	check(db.QueryRow(ctx, `SELECT 1 FROM scheduler_batches WHERE id=$1 AND agent=$2 AND attempt=$3 AND state='waiting' AND collaboration_id=$4`,
		waiting.Batch, spec.From, waiting.Attempt, waiting.Task).Scan(nil))
	// The original owner can return, but the waiting attempt predates both transfers.
	back := collaboration.TransferSpec{From: spec.To, To: spec.From, Tasks: []string{waiting.Task}}
	check(db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&back.ID))
	call(s.protected(command(s, collaboration.Transfer)), "transfer", admin, back, 200)
	call(s.confirmTransfer, "accept", login("lead", "east", "abc123"), acceptance{Transfer: back.ID, Task: waiting.Task}, 200)
	send(late, waiting, value, false)
	finish(late)
	direct := take(attach(root, "manager", "worker", "control", true))
	send(direct, top, readOwn(), true)
	finish(direct)
	t.Logf("old route blocked, unrelated report delivered, clean task accepted without AB access, resume original=%d recipient=%d", oldCode, newCode)
}
