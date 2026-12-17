	recipient := login("peer", "east", "abc123")
	original := take(attach(root, "manager", "lead", "handoff", true))
	send(original, top, expected, true)
	run(original.Agent, scheduler.Request{Action: "wait", ID: original.Batch, Attempt: original.Attempt})
	spec := collaboration.TransferSpec{From: original.Agent, To: agents["peer"], Tasks: []string{original.Task}}
	check(db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&spec.ID))
	call(s.protected(command(s, collaboration.Transfer)), "transfer", admin, spec, 200)
	call(s.confirmTransfer, "accept", recipient, acceptance{Transfer: spec.ID, Task: original.Task}, 200)
	check(queue.ResumeTransfer(ctx, spec.To, scheduler.Transfer{
		Agent: original.Agent, Plan: "work", Occurrence: "handoff", TaskID: original.Task,
		TransferID: spec.ID, BatchID: original.Batch, Attempt: original.Attempt,
	}, collaboration.LockAcceptedTransfer))
	var accepted collaboration.Task
	check(commit(func(tx pgx.Tx) error {
		var e error
		accepted, e = collaboration.CurrentTask(ctx, tx, collaboration.BatchRef{Agent: original.Agent, Plan: "work", Occurrence: "handoff"})
		return e
	}))
	current := take(accepted)
	check(db.QueryRow(ctx, `SELECT 1 FROM scheduler_batches
 WHERE id=$1 AND agent=$2 AND executor=$3 AND execution_transfer=$4 AND collaboration_id=$5
 AND state='running' AND attempt=$6 AND attempt>$7 AND expires>clock_timestamp()`,
		current.Batch, original.Agent, spec.To, spec.ID, original.Task, current.Attempt, original.Attempt).Scan(nil))
	send(original, top, expected, false)
	oldAgent := current
	oldAgent.Agent = original.Agent
	send(oldAgent, top, expected, false)
	oldTurn := current
	oldTurn.Attempt = original.Attempt
	send(oldTurn, top, expected, false)
	send(current, top, expected, true)
	unrelated := take(attach(root, "manager", "worker", "sibling", true))
	send(current, unrelated, expected, false)
	finish(unrelated)

	// Isolate denial checks in separate transactions on the same live lease.
	blocked := func(change func(pgx.Tx) error) {
		t.Helper()
		tx, e := db.Begin(ctx)
		check(e)
		defer tx.Rollback(ctx)
		check(change(tx))
		e = dispatch.DeliverReport(ctx, tx, current, top, func() error {
			t.Fatal("unauthorized handoff")
			return nil
		})
		if !errors.Is(e, governance.Forbidden) {
			t.Fatal("unexpected denial", e)
		}
	}
	for _, operator := range []string{"peer", "manager"} {
		blocked(func(tx pgx.Tx) error {
			return oit.DisableIn(ctx, tx, oit.Binding{Agent: agents[operator], Identity: oit.Identity{Ledger: "east", Operator: operator}})
		})
		blocked(func(tx pgx.Tx) error {
			if _, e := governance.SaveTemplate(ctx, tx, governance.Template{Name: "stop", Rules: map[string]string{"tool:scheduler": "deny"}}); e != nil {
				return e
			}
			_, e := governance.Assign(ctx, tx, governance.Assignment{Scope: "agent:" + agents[operator], Template: "stop"})
			return e
		})
	}

	var notices []dispatch.Execution
	check(dispatch.WithdrawAndNotify(ctx, db, top.Agent, original.Task, func(n dispatch.Execution) {
		notices = append(notices, n)
	}))
	if len(notices) != 1 || notices[0] != current {
		t.Fatalf("withdrawal got %+v, want %+v", notices, current)
	}
	check(db.QueryRow(ctx, "SELECT 1 FROM scheduler_batches WHERE id=$1 AND state='cancelled'", original.Batch).Scan(nil))
	send(current, top, expected, false)
	control := take(attach(root, "manager", "lead", "unmoved", true))
	send(control, top, expected, true)
	finish(control)
	t.Log("only the current recipient reported to the original parent, withdrawal blocked late results")
}
