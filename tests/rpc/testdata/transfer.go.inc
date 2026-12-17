	key := func(e dispatch.Execution) freehandhost.TaskAttempt {
		return freehandhost.TaskAttempt{TaskID: e.Task, BatchID: e.Batch, Agent: e.Agent, Attempt: e.Attempt}
	}
	submit := func(e dispatch.Execution) {
		run(e.Agent, scheduler.Request{Action: "submit", ID: e.Batch, Attempt: e.Attempt, Reference: e.Task})
	}
	var runs freehandhost.TaskRuns
	submit(top)
	submit(current)
	text, err := directory.RunTask(ctx, &runs, key(current), "collab:handoff:work:private")
	check(err)
	if text != expected.Amount {
		t.Fatal("unexpected report")
	}
	check(directory.CheckAttempt(ctx, key(current)))
	check(directory.CheckAttempt(ctx, key(top)))
	// DeliverReport only stages the allowed field locally. Consume after commit.
	report := send(current, top, summary{Amount: text}, true)
	receipt, err := directory.RunTask(ctx, &runs, key(top), "collab:handoff:return:"+report.Amount)
	check(err)
	if receipt != "received" {
		t.Fatal("missing parent receipt")
	}

	// Continue on the same submitted attempt while two independent turns run.
	type result struct {
		text string
		err  error
	}
	start := func(e dispatch.Execution, message string) <-chan result {
		done := make(chan result, 1)
		go func() {
			text, err := directory.RunTask(ctx, &runs, key(e), message)
			done <- result{text, err}
		}()
		return done
	}
	source := take(attach(root, "manager", "lead", "source", true))
	other := take(attach(root, "manager", "worker", "other", true))
	submit(source)
	submit(other)
	left := start(source, "collab:source-late:work:ping")
	right := start(other, "collab:other-late:work:ping")
	moved := start(current, "collab:handoff:work:interrupt")
	checkpoint(t, "running")

	var hits int
	check(dispatch.WithdrawAndNotify(ctx, db, top.Agent, original.Task, func(e dispatch.Execution) {
		if e != current {
			t.Fatal("wrong execution")
		}
		check(db.QueryRow(ctx, "SELECT 1 FROM collaboration_tasks WHERE id=$1 AND withdrawn_at IS NOT NULL", e.Task).Scan(nil))
		if !runs.Interrupt(key(e)) {
			t.Fatal("missed native turn")
		}
		hits++
	}))
	stopped := <-moved
	if hits != 1 || !errors.Is(stopped.err, freehand.ErrCancelled) || stopped.text != "" {
		t.Fatal("missing native cancellation", stopped.err)
	}
	if !errors.Is(directory.CheckAttempt(ctx, key(current)), oit.ErrDenied) {
		t.Fatal("withdrawn executor still admitted")
	}
	// Probe the independent delivery gate with the identical projection.
	check(directory.CheckAttempt(ctx, key(top)))
	send(current, top, report, false)
	raw, err := json.Marshal(scheduler.Request{Action: "done", ID: current.Batch, Attempt: current.Attempt, Evidence: "late"})
	check(err)
	if queue.Handle(ctx, current.Agent, false, raw).Code != 409 {
		t.Fatal("late completion not fenced")
	}
	checkpoint(t, "stopped")
	complete := func(e dispatch.Execution, done <-chan result, want string) {
		t.Helper()
		r := <-done
		check(r.err)
		if r.text != want {
			t.Fatal("lost control reply")
		}
		check(directory.CheckAttempt(ctx, key(e)))
		run(e.Agent, scheduler.Request{Action: "done", ID: e.Batch, Attempt: e.Attempt, Evidence: "received"})
	}
	complete(source, left, "pong-source-late")
	complete(other, right, "pong-other-late")
	check(directory.CheckAttempt(ctx, key(top)))
	run(top.Agent, scheduler.Request{Action: "done", ID: top.Batch, Attempt: top.Attempt, Evidence: receipt})
}
