	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, db, fn) }
	_, err = db.Exec(ctx, scheduler.Schema+collaboration.Schema+scheduler.TaskSchema)
	must(err)
	dir := governance.Directory{Identities: ids}
	peer := governance.Agent{ID: "procurement", Kind: oit.User, Ledger: "east", Operator: "manager", Department: "buy"}
	must(commit(func(tx pgx.Tx) error {
		_, e := dir.Create(ctx, tx, peer)
		return e
	}))
	otherLogin := oittest.LoginAs(t, peer.Ledger, peer.Operator)
	recipient := oit.Binding{Agent: peer.ID, Identity: oit.Identity{Ledger: peer.Ledger, Operator: peer.Operator}}
	must(ids.Connect(ctx, recipient, otherLogin.Token))
	must(commit(func(tx pgx.Tx) error {
		enabled := true
		if _, e := dir.Activate(ctx, tx, governance.Activation{Agent: peer.ID, Enabled: &enabled}); e != nil {
			return e
		}
		if _, e := governance.SaveTemplate(ctx, tx, governance.Template{Name: "schedule", Rules: map[string]string{"tool:scheduler": "allow"}}); e != nil {
			return e
		}
		_, e := governance.Assign(ctx, tx, governance.Assignment{Scope: "department:test", Template: "schedule"})
		return e
	}))
	queue := scheduler.Queue{DB: db}
	plan, err := json.Marshal(scheduler.Request{Action: "plan", Plan: "extract", Task: "allocation", Kind: "event"})
	must(err)
	if reply := queue.Handle(ctx, h.agent, false, plan); reply.Code != 200 {
		t.Fatal("plan", reply.Code)
	}
	bill := oit.AllocationScope{Party: "S1", Brand: "B1", From: "20260101", Through: "20260103", BillID: 101}
	display := func(q oit.AllocationScope) collaboration.Scope {
		return collaboration.Scope{Origin: "采购自办", Purpose: "核对指定账单", Work: "提取可见核销分配", Data: fmt.Sprintf("%s 供应商 %s 分类 %s 发生日 %s 至 %s 原账单 %d", b.Ledger, q.Party, q.Brand, q.From, q.Through, q.BillID), Operation: "只读 C 类 DB 动作 B", Expected: "仅凭证号、行号、发生日和分配金额"}
	}
	scope := display(bill)
	employee := b.Identity
	key, sign := signer(t)
	ask := func(event string) collaboration.Intent {
		i := collaboration.Intent{Employee: employee, Action: "approved"}
		must(queue.SignalTask(ctx, h.agent, "extract", event, func(tx pgx.Tx) (string, error) {
			task, e := collaboration.RegisterTask(ctx, tx, collaboration.BatchRef{Agent: h.agent, Plan: "extract", Occurrence: event})
			if e != nil {
				return "", e
			}
			i.RequestID, e = collaboration.Ask(ctx, tx, recipient.Agent, h.agent, task.ID, scope)
			return task.ID, e
		}))
		must(commit(func(tx pgx.Tx) error {
			var e error
			i.Shown, e = collaboration.Review(ctx, tx, i.RequestID, employee)
			return e
		}))
		if i.Shown.Department != peer.Department || i.Shown.Scope != scope || i.Shown.Requester != peer.ID || i.Shown.Responder != h.agent {
			t.Fatal("wrong display")
		}
		return i
	}
	decide := func(i collaboration.Intent) {
		proof := sign(i)
		must(commit(func(tx pgx.Tx) error { return collaboration.ApplySignedIntent(ctx, tx, i, key, proof) }))
	}
	type result struct {
		to, number   string
		item         int64
		date, amount string
	}
	var sent []result
	queries := 0
	run := func(i collaboration.Intent, to string, q oit.AllocationScope, beforeSend func()) error {
		admit := func(tx pgx.Tx) error {
			got, e := collaboration.Approved(ctx, tx, i.RequestID, i.Shown.TaskID, h.agent)
			if e != nil {
				return e
			}
			if got != i.Shown || got.Scope != display(q) || got.Requester != to {
				return governance.Forbidden
			}
			who, e := ids.Organization(ctx, oit.Request{Agent: to, Sessions: map[string]string{peer.Ledger: otherLogin.Token}})
			if e != nil || who != recipient.Identity {
				return governance.Forbidden
			}
			return nil
		}
		if e := commit(admit); e != nil {
			return e
		}
		queries++
		rows, err := h.allocationProbe(ctx, login, q)
		must(err)
		// COMPARE
		if beforeSend != nil {
			beforeSend()
		}
		return commit(func(tx pgx.Tx) error {
			if e := admit(tx); e != nil {
				return e
			}
			r := rows[0]
			sent = append(sent, result{to, r.VoucherNumber, r.ItemID, r.Date, r.Amount})
			return nil
		})
	}
	deny := func(e error) {
		t.Helper()
		if !errors.Is(e, governance.Forbidden) {
			t.Fatal("expected forbidden", e)
		}
	}
	first := ask("first")
	deny(run(first, peer.ID, bill, nil))
	decide(first)
	other := bill
	other.BillID++
	deny(run(first, peer.ID, other, nil))
	deny(run(first, h.agent, bill, nil))
	next := ask("next")
	deny(run(next, peer.ID, bill, nil))
	if queries != 0 {
		t.Fatal("read outside approved request")
	}
	must(run(first, peer.ID, bill, nil))
	decide(next)
	deny(run(next, peer.ID, bill, func() {
		must(commit(func(tx pgx.Tx) error {
			var e error
			next.Shown, e = collaboration.ReviewRevocation(ctx, tx, next.RequestID, employee)
			return e
		}))
		next.Action = "revoked"
		decide(next)
	}))
	lost := ask("lost")
	decide(lost)
	deny(run(lost, peer.ID, bill, func() { must(ids.Stop(ctx, recipient, oit.Unbound)) }))
	if queries != 3 || len(sent) != 1 || sent[0] != (result{"procurement", "DB-11", 2, "20260102", "30.00"}) {
		t.Fatal("unexpected delivery")
	}
	must(db.QueryRow(ctx, `SELECT 1 FROM collaboration_requests WHERE requester=$1 AND responder=$2 AND decided_by=$2
 HAVING count(*) FILTER(WHERE state='approved' AND id IN ($3,$5))=2
 AND count(*) FILTER(WHERE state='revoked' AND id=$4 AND stopped_at IS NOT NULL)=1`, peer.ID, h.agent, first.RequestID, next.RequestID, lost.RequestID).Scan(nil))
	t.Log("one scoped allocation delivered locally, revocation and unbinding withheld in-flight results")
}
