	checkpoint(t, "bound")
	take := func(task collaboration.Task) dispatch.Execution {
		t.Helper()
		b := run(task.Owner, scheduler.Request{Action: "claim"}).(scheduler.Batch)
		run(task.Owner, scheduler.Request{Action: "submit", ID: b.ID, Attempt: b.Attempt, Reference: task.ID})
		return dispatch.Execution{Task: task.ID, Agent: task.Owner, Batch: b.ID, Attempt: b.Attempt}
	}
	finish := func(e dispatch.Execution) {
		run(e.Agent, scheduler.Request{Action: "done", ID: e.Batch, Attempt: e.Attempt, Evidence: "received"})
	}
	var runs freehandhost.TaskRuns
	turn := func(e dispatch.Execution, phase string, value summary, want string) string {
		t.Helper()
		k := freehandhost.TaskAttempt{TaskID: e.Task, Agent: e.Agent, BatchID: e.Batch, Attempt: e.Attempt}
		reply, err := directory.RunTask(ctx, &runs, k, "report49:"+phase+":"+value.Amount+" "+value.Number)
		check(err)
		if reply != want {
			t.Fatal("unexpected native response", phase)
		}
		return reply
	}
	// Only verified fields from the worker's own read can leave its context.
	work := func(e dispatch.Execution, phase string) summary {
		t.Helper()
		value := readOwn()
		value.Amount = turn(e, phase, summary{Number: value.Number + " worker-private", Amount: value.Amount}, value.Amount)
		return value
	}
	root := attach(collaboration.Task{}, "manager", "manager", "root", true)
	top := take(root)
	lead := attach(root, "manager", "lead", "split", true)
	mid := take(lead)
	sub := take(attach(lead, "lead", "worker", "child", true))
	value := work(sub, "child")
	// send only stages the projection locally. Consume after commit.
	received := send(sub, mid, value, true)
	amount := turn(mid, "aggregate", received, received.Amount)
	finish(sub)
	total := send(mid, top, summary{Amount: amount}, true)
	turn(top, "via-lead", total, "received")
	finish(mid)
	checkpoint(t, "chain")

	direct := take(attach(root, "manager", "worker", "direct", true))
	value = work(direct, "direct")
	total = send(direct, top, summary{Amount: value.Amount}, true)
	turn(top, "direct-total", total, "received")
	finish(direct)
	finish(top)
}
