	var runs freehandhost.TaskRuns
	for _, event := range []string{"balance", "revoked"} {
		id, shown := ask("procurement", "finance", event)
		decide(id, shown, "approved")
		var waiting scheduler.Batch
		check(db.QueryRow(ctx, `SELECT id,attempt FROM scheduler_batches
 WHERE collaboration_id=$1 AND state='waiting'`, shown.TaskID).Scan(&waiting.ID, &waiting.Attempt))
		run(shown.Responder, scheduler.Request{Action: "resume", ID: waiting.ID, Attempt: waiting.Attempt})
		b := run(shown.Responder, scheduler.Request{Action: "claim"}).(scheduler.Batch)
		if b.ID != waiting.ID || b.Attempt != waiting.Attempt+1 {
			t.Fatal("wrong finance claim")
		}
		authorized := func(tx pgx.Tx) error {
			active, e := collaboration.Approved(ctx, tx, id, shown.TaskID, shown.Responder)
			if e != nil || active != shown {
				return governance.Forbidden
			}
			return nil
		}
		check(commit(func(tx pgx.Tx) error {
			if err := authorized(tx); err != nil {
				return err
			}
			return scheduler.Allowed(ctx, tx, shown.Responder, op)
		}))
		run(shown.Responder, scheduler.Request{Action: "submit", ID: b.ID, Attempt: b.Attempt, Reference: id})
		k := freehandhost.TaskAttempt{TaskID: shown.TaskID, Agent: shown.Responder, BatchID: b.ID, Attempt: b.Attempt}
		supplier, e := runs.Run(ctx, db, k, shown.Scope.Work+"，仅返回供应商编号。"+shown.Scope.Data)
		check(e)
		var afterRead func()
		if event == "revoked" {
			afterRead = func() { decide(id, shown, "revoked") }
		}
		// The trusted tool binds the model's argument to the signed filters.
		e = perform(id, shown, shown.Requester, supplier, "ok", afterRead)
		if e != nil {
			if afterRead == nil {
				t.Fatal(e)
			}
			denied(e)
			run(shown.Responder, scheduler.Request{Action: "denied", ID: b.ID, Attempt: b.Attempt, Progress: "revoked"})
			continue
		}
		// Only consume the committed projection. Never pass report rows to the requester.
		result := sent[len(sent)-1]
		run(shown.Responder, scheduler.Request{Action: "progress", ID: b.ID, Attempt: b.Attempt})
		check(oit.CheckPayables(ctx, oit.Binding{Agent: shown.Responder, Identity: users[shown.Responder]}))
		check(commit(authorized))
		reply, e := freehand.RunTask(ctx, freehandhost.Command(db)(ctx, result.To), "ds_012 报表余额合计 "+result.Balance)
		check(e)
		if reply != "received" {
			t.Fatal("missing procurement receipt")
		}
		run(shown.Responder, scheduler.Request{Action: "done", ID: b.ID, Attempt: b.Attempt, Evidence: reply})
		checkpoint(t, "delivered")
	}
	if queries != 2 {
		t.Fatal("expected both scoped reads before release checks")
	}
	var nonce [16]byte
	_, err = rand.Read(nonce[:])
	check(err)
