	gate := func(e dispatch.Execution, allow bool) {
		t.Helper()
		err := directory.CheckAttempt(ctx, freehandhost.TaskAttempt{
			Agent: e.Agent, TaskID: e.Task, BatchID: e.Batch, Attempt: e.Attempt,
		})
		if allow {
			check(err)
		} else if !errors.Is(err, oit.ErrDenied) && !errors.Is(err, governance.Forbidden) {
			t.Fatal("expected host denial", err)
		}
	}
	submit := func(e dispatch.Execution) {
		run(e.Agent, scheduler.Request{Action: "submit", ID: e.Batch, Attempt: e.Attempt, Reference: e.Task})
		gate(e, true)
	}
	gate(current, false)
	submit(current)
	gate(oldAgent, false)
	gate(oldTurn, false)
	control := take(attach(root, "manager", "lead", "unmoved", true))
	submit(control)
	switch os.Getenv("ZA57_STOP") {
	case "mismatch":
		// Fault injection in this disposable database only. Keep executor and lease intact.
		check(db.QueryRow(ctx, `UPDATE scheduler_batches SET execution_transfer=gen_random_uuid()
 WHERE id=$1 AND execution_transfer=$2 AND executor=$3 AND attempt=$4 RETURNING 1`,
			current.Batch, spec.ID, current.Agent, current.Attempt).Scan(nil))
	case "withdrawal":
		check(dispatch.Withdraw(ctx, db, top.Agent, original.Task))
	case "policy":
		check(commit(func(tx pgx.Tx) error {
			_, err := governance.SaveTemplate(ctx, tx, governance.Template{Name: "blocked", Rules: map[string]string{"tool:scheduler": "deny"}})
			if err != nil {
				return err
			}
			_, err = governance.Assign(ctx, tx, governance.Assignment{Scope: "agent:" + current.Agent, Template: "blocked"})
			return err
		}))
	case "binding":
		check(ids.Stop(ctx, oit.Binding{Agent: current.Agent, Identity: oit.Identity{Ledger: "east", Operator: "peer"}}, oit.Disabled))
	default:
		t.Fatal("missing stop case")
	}
	gate(current, false)
	gate(control, true)
	t.Log("host admitted only submitted current executor, stopped on", os.Getenv("ZA57_STOP"))
}
