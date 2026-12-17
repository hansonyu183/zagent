if mode == "execution" {
	ref := f.Batch("bob", "work", "")
	key := scheduler.Transfer{Agent: ref.Agent, Plan: ref.Plan, Occurrence: ref.Occurrence}
	check(commit(func(tx pgx.Tx) error {
		task, e := collaboration.RegisterTask(ctx, tx, ref)
		key.TaskID = task.ID
		return e
	}))
	check(db.QueryRow(ctx, "SELECT id,attempt,gen_random_uuid()::text FROM scheduler_batches WHERE collaboration_id=$1", key.TaskID).Scan(&key.BatchID, &key.Attempt, &key.TransferID))
	before, old := capture()
	spec := collaboration.TransferSpec{From: ref.Agent, To: "alice", ID: key.TransferID, Tasks: []string{key.TaskID}}
	call(s.protected(command(s, collaboration.Transfer)), "transfer", admin, spec, 200)
	call(s.confirmTransfer, "accept", recipient, acceptance{Transfer: spec.ID, Task: key.TaskID}, 200)
	resume := func(pool *pgxpool.Pool) error {
		return (scheduler.Queue{DB: pool}).ResumeTransfer(ctx, spec.To, key, collaboration.LockAcceptedTransfer)
	}
	check(resume(db))
	b := f.Run(spec.To, scheduler.Request{Action: "claim"}).(scheduler.Batch)
	if b.ID != key.BatchID || b.Attempt != key.Attempt+1 || b.State != "running" {
		t.Fatal(b)
	}
	f.Run(spec.To, scheduler.Request{Action: "submit", ID: b.ID, Attempt: b.Attempt, Reference: key.TaskID})
	after, recent := capture()
	// A synthetic external ledger survives loss of the response. Never write again on recovery.
	_, err = db.Exec(ctx, "CREATE TABLE receipts AS SELECT $1::text AS ref", key.TaskID)
	check(err)
	f.Run(spec.To, scheduler.Request{Action: "unknown", ID: b.ID, Attempt: b.Attempt})
	restore := func(label, dir, snapshot, state string) {
		t.Helper()
		target := "za_restore_" + name + "_" + label
		check(recovery.RestorePlatform(ctx, snapshot, dir, target))
		defer func() { _, e := db.Exec(ctx, "DROP DATABASE "+pgx.Identifier{target}.Sanitize()); check(e) }()
		dst, e := pgxpool.New(ctx, "dbname="+target)
		check(e)
		defer dst.Close()
		check(dst.QueryRow(ctx, `SELECT 1 FROM recovery_batches WHERE snapshot=$1 AND id=$2 AND agent=$3 AND plan=$4
 AND original->>'collaboration_id'=$5 AND original->>'occurrence'=$6
 AND NOT EXISTS(SELECT FROM collaboration_tasks)
 AND CASE WHEN $7 THEN original->>'executor'=$8 AND original->>'execution_transfer'=$9
 AND original->>'state'='running' AND original->>'operation_ref'=$5 AND (original->>'attempt')::int=$10
 ELSE original->>'executor' IS NULL AND original->>'execution_transfer' IS NULL
 AND original->>'state'='waiting' AND (original->>'attempt')::int=$11 END`,
			snapshot, b.ID, ref.Agent, ref.Plan, key.TaskID, ref.Occurrence, snapshot == recent, spec.To, spec.ID, b.Attempt, key.Attempt).Scan(nil))
		for _, agent := range []string{spec.From, spec.To} {
			check(recovery.Reconcile(ctx, target, name, snapshot, agent, ""))
			activate(dst, agent)
			if recovery.Reconcile(ctx, target, name, snapshot, agent, ref.Plan) != recovery.Conflict {
				t.Fatal("unsafe release", agent)
			}
			send := func(q scheduler.Request, want int) {
				t.Helper()
				raw, e := json.Marshal(q)
				check(e)
				r := (scheduler.Queue{DB: dst}).Handle(ctx, agent, q.Action == "resume" || q.Action == "signal" || q.Action == "tick", raw)
				if r.Code != want || r.Data != nil {
					t.Fatalf("%s %s: %d want %d or unexpected data", agent, q.Action, r.Code, want)
				}
			}
			send(scheduler.Request{Action: "resume", ID: key.BatchID, Attempt: key.Attempt}, 409)
			send(scheduler.Request{Action: "done", ID: b.ID, Attempt: b.Attempt, Evidence: "late"}, 409)
			send(scheduler.Request{Action: "plan", Plan: ref.Plan, Kind: "event", Task: "replay", Resource: scheduler.Permission}, 409)
			send(scheduler.Request{Action: "signal", Plan: ref.Plan, Kind: "event", Event: ref.Occurrence}, 409)
			send(scheduler.Request{Action: "plan", Plan: "fresh", Kind: "event", Task: "control", Resource: scheduler.Permission}, 200)
			send(scheduler.Request{Action: "tick"}, 200)
			send(scheduler.Request{Action: "claim"}, 200)
		}
		if resume(dst) == nil {
			t.Fatal("transfer replayed")
		}
		check(dst.QueryRow(ctx, `SELECT 1 WHERE NOT EXISTS(SELECT FROM scheduler_batches)
 AND NOT EXISTS(SELECT FROM scheduler_plans WHERE plan<>'fresh') AND NOT EXISTS(SELECT FROM recovery_plans WHERE released_at IS NOT NULL)`).Scan(nil))
		check(db.QueryRow(ctx, `SELECT 1 FROM scheduler_batches WHERE id=$1 AND state=$2 AND executor=$3 AND execution_transfer=$4
 AND operation_ref=$5 AND (SELECT count(*) FROM receipts WHERE ref=$5)=1`, b.ID, state, spec.To, spec.ID, key.TaskID).Scan(nil))
		t.Log(label, "history isolated, authoritative state", state, "one receipt")
	}
	restore("after", after, recent, "verify")
	verify := f.Run(spec.To, scheduler.Request{Action: "claim"}).(scheduler.Batch)
	if verify.ID != b.ID || verify.Attempt != b.Attempt+1 || verify.State != "checking" || verify.Reference != key.TaskID {
		t.Fatal(verify)
	}
	check(db.QueryRow(ctx, "SELECT 1 FROM receipts WHERE ref=$1", verify.Reference).Scan(nil))
	f.Run(spec.To, scheduler.Request{Action: "verified", ID: b.ID, Attempt: verify.Attempt, Evidence: "receipt"})
	restore("before", before, old, "done")
	return
}
