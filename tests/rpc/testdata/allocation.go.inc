	handle := func(q scheduler.Request) any {
		raw, err := json.Marshal(q)
		must(err)
		reply := queue.Handle(ctx, h.agent, q.Action == "resume", raw)
		if reply.Code != 200 {
			t.Fatal(q.Action, reply.Code)
		}
		return reply.Data
	}
	for _, event := range []string{"allocation", "revoked"} {
		i := ask(event)
		batch := handle(scheduler.Request{Action: "claim"}).(scheduler.Batch)
		var task string
		must(db.QueryRow(ctx, "SELECT collaboration_id::text FROM scheduler_batches WHERE id=$1", batch.ID).Scan(&task))
		if task != i.Shown.TaskID {
			t.Fatal("wrong allocation task")
		}
		handle(scheduler.Request{Action: "wait", ID: batch.ID, Attempt: batch.Attempt})
		decide(i)
		handle(scheduler.Request{Action: "resume", ID: batch.ID, Attempt: batch.Attempt})
		active := handle(scheduler.Request{Action: "claim"}).(scheduler.Batch)
		if active.ID != batch.ID || active.Attempt != batch.Attempt+1 {
			t.Fatal("wrong finance claim")
		}
		k := freehandhost.TaskAttempt{Agent: h.agent, TaskID: task, BatchID: active.ID, Attempt: active.Attempt}
		handle(scheduler.Request{Action: "submit", ID: k.BatchID, Attempt: k.Attempt, Reference: i.RequestID})
		if event == "revoked" {
			deny(run(k, i, peer.ID, bill, func() {
				must(commit(func(tx pgx.Tx) error {
					var e error
					i.Shown, e = collaboration.ReviewRevocation(ctx, tx, i.RequestID, employee)
					return e
				}))
				i.Action = "revoked"
				decide(i)
			}))
			handle(scheduler.Request{Action: "denied", ID: k.BatchID, Attempt: k.Attempt, Progress: event})
			continue
		}
		// Renew before D's final approval and recipient check, never between release and Pi.
		must(run(k, i, peer.ID, bill, func() {
			handle(scheduler.Request{Action: "progress", ID: k.BatchID, Attempt: k.Attempt})
		}))
		r := sent[0]
		message := fmt.Sprintf("核销分配 凭证号 %s 行号 %d 发生日 %s 分配金额 %s", r.number, r.item, r.date, r.amount)
		reply, err := freehand.RunTask(ctx, freehandhost.Command(db)(ctx, r.to), message)
		must(err)
		if reply != "received" {
			t.Fatal("missing procurement receipt")
		}
		handle(scheduler.Request{Action: "done", ID: k.BatchID, Attempt: k.Attempt, Evidence: reply})
		var page struct {
			Items []struct {
				oit.Allocation
				Action, VoucherType string
			}
		}
		oittest.CheckAllocationPage(t, &page)
		var matches []result
		for _, row := range page.Items {
			if row.Action == "B" && row.VoucherType == "DB" && row.BillID == 101 {
				matches = append(matches, result{peer.ID, row.VoucherNumber, row.ItemID, row.Date, row.Amount})
			}
		}
		if len(matches) != 1 || matches[0] != r {
			t.Fatal("independent C/flows mismatch")
		}
		checkpoint(t, "delivered")
	}
	if queries != 2 || len(sent) != 1 {
		t.Fatal("unexpected allocation reads or releases")
	}
}
