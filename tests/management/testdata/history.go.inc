	fmt.Fprintln(os.Stderr, "checking signed history collaboration")
	// Only the responder's trusted host has the Inbox, held copy and source session.
	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, r.Platform, fn) }
	_, err = r.Platform.Exec(ctx, scheduler.Schema+collaboration.Schema+scheduler.TaskSchema)
	check(err)
	dir := governance.Directory{Identities: service}
	peer := governance.Agent{ID: "requester", Kind: oit.User, Ledger: "west", Operator: "manager", Department: "review"}
	check(commit(func(tx pgx.Tx) error {
		_, e := dir.Create(ctx, tx, peer)
		return e
	}))
	otherLogin := oittest.LoginAs(t, peer.Ledger, peer.Operator)
	check(service.Connect(ctx, oit.Binding{Agent: peer.ID, Identity: oit.Identity{Ledger: peer.Ledger, Operator: peer.Operator}}, otherLogin.Token))
	check(commit(func(tx pgx.Tx) error {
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
	other := r.Inbox
	other.Current = func(ctx context.Context, _, _, _ string) (freehand.Scope, error) {
		id, e := service.Organization(ctx, oit.Request{Agent: peer.ID, Sessions: map[string]string{peer.Ledger: otherLogin.Token}})
		if e != nil {
			return freehand.Scope{}, e
		}
		return freehandhost.ResolveSelf(ctx, r.Platform, id)
	}
	var m freehand.Message
	check(json.Unmarshal(batch[2].Message, &m))
	requester, err := other.Current(ctx, "read", m.MessageID, m.ConversationID)
	check(err)
	if requester.Agent != peer.ID {
		t.Fatal("wrong requester")
	}
	queue := scheduler.Queue{DB: r.Platform}
	plan, err := json.Marshal(scheduler.Request{Action: "plan", Plan: "extract", Task: "single history marker", Kind: "event"})
	check(err)
	if reply := queue.Handle(ctx, s.Agent, false, plan); reply.Code != 200 {
		t.Fatal("plan", reply.Code)
	}
	scope := collaboration.Scope{Origin: "本人核对", Purpose: "比对标记", Work: "只提取指定跟进回复的颜色", Data: fmt.Sprintf("%s AB-1 %s %s followup", s.Ledger, m.ConversationID, m.MessageID), Operation: "历史只读", Expected: "仅颜色，不含原文"}
	employee := oit.Identity{Ledger: s.Ledger, Operator: s.Operator}
	key, sign := signer(t)
	ask := func(event string) collaboration.Intent {
		i := collaboration.Intent{Employee: employee, Action: "approved"}
		check(queue.SignalTask(ctx, s.Agent, "extract", event, func(tx pgx.Tx) (string, error) {
			task, e := collaboration.RegisterTask(ctx, tx, collaboration.BatchRef{Agent: s.Agent, Plan: "extract", Occurrence: event})
			if e != nil {
				return "", e
			}
			i.RequestID, e = collaboration.Ask(ctx, tx, requester.Agent, s.Agent, task.ID, scope)
			return task.ID, e
		}))
		check(commit(func(tx pgx.Tx) error {
			var e error
			i.Shown, e = collaboration.Review(ctx, tx, i.RequestID, employee)
			return e
		}))
		if i.Shown.Scope != scope || i.Shown.Requester != peer.ID || i.Shown.Responder != s.Agent {
			t.Fatal("wrong display")
		}
		return i
	}
	decide := func(i collaboration.Intent) {
		proof := sign(i)
		check(commit(func(tx pgx.Tx) error { return collaboration.ApplySignedIntent(ctx, tx, i, key, proof) }))
	}
	authorize := func(tx pgx.Tx, i collaboration.Intent, to string) error {
		got, e := collaboration.Approved(ctx, tx, i.RequestID, i.Shown.TaskID, s.Agent)
		if e != nil {
			return e
		}
		if got != i.Shown || got.Scope != scope || got.Requester != to {
			return governance.Forbidden
		}
		return nil
	}
	// Keep the exact checked hit and its request together inside the host.
	type heldTurn struct {
		intent collaboration.Intent
		copy   freehand.HistoryCopy
	}
	extract := func(i collaboration.Intent, term string) (heldTurn, error) {
		if e := commit(func(tx pgx.Tx) error { return authorize(tx, i, peer.ID) }); e != nil {
			return heldTurn{}, e
		}
		c, e := search(term, m)
		return heldTurn{i, c}, e
	}
	var sent []string
	release := func(hit heldTurn, to string) error {
		// Read rechecks the same original turn, including inherited AB sources.
		// HistoryCopy has no public text accessor. Never unwrap a model summary.
		return commit(func(tx pgx.Tx) error {
			if e := authorize(tx, hit.intent, to); e != nil {
				return e
			}
			text, e := r.Inbox.Read(ctx, m.MessageID, m.ConversationID)
			if e != nil {
				return e
			}
			color, ok := strings.CutSuffix(text, "-followup")
			if !ok || (color != "violet" && color != "green") {
				return governance.Forbidden
			}
			sent = append(sent, to+"/"+color)
			return nil
		})
	}
	consume := func(hit heldTurn) error {
		if e := commit(func(tx pgx.Tx) error { return authorize(tx, hit.intent, peer.ID) }); e != nil {
			return e
		}
		_, e := r.Inbox.SummarizeAB(ctx, hit.copy)
		return e
	}
	checked = nil
	i := ask("marker")
	if _, err = extract(i, "followup"); !errors.Is(err, governance.Forbidden) {
		t.Fatal("pending")
	}
	decide(i)
	if text, e := other.Read(ctx, m.MessageID, m.ConversationID); !errors.Is(e, freehand.ErrUnknown) || text != "" {
		t.Fatal("direct peer read")
	}
	if _, e := extract(i, "green"); !errors.Is(e, governance.Forbidden) {
		t.Fatal("wrong turn")
	}
	if len(checked) != 0 {
		t.Fatal("unapproved source lookup")
	}
	approved, err := extract(i, "followup")
	check(err)
	if _, e := other.SummarizeAB(ctx, approved.copy); e == nil {
		t.Fatal("foreign consumption")
	}
	check(consume(approved))
	if !errors.Is(release(approved, s.Agent), governance.Forbidden) {
		t.Fatal("wrong recipient")
	}
	check(release(approved, peer.ID))
	late := ask("late")
	decide(late)
	stale, err := extract(late, "followup")
	check(err)
	check(commit(func(tx pgx.Tx) error {
		var e error
		late.Shown, e = collaboration.ReviewRevocation(ctx, tx, late.RequestID, employee)
		return e
	}))
	late.Action = "revoked"
	decide(late)
	if !errors.Is(consume(stale), governance.Forbidden) || !errors.Is(release(stale, peer.ID), governance.Forbidden) {
		t.Fatal("revoked approval")
	}
	lost := ask("lost")
	decide(lost)
	held, err := extract(lost, "followup")
	check(err)
	fmt.Println("held")
	var signal string
	if _, err = fmt.Scanln(&signal); err != nil || signal != "restricted" {
		t.Fatal("missing restriction")
	}
	checked = nil
	if e := consume(held); e == nil || calls != 4 {
		t.Fatal("revoked content consumed")
	}
	if release(held, peer.ID) == nil || len(checked) != 2 || checked[0] != "AB-1" || checked[1] != "AB-1" {
		t.Fatal("source not rechecked")
	}
	check(r.Platform.QueryRow(ctx, `SELECT 1 FROM collaboration_requests
 WHERE requester=$1 AND responder=$2 AND decided_by=$2 AND id IN ($3,$4,$5)
 HAVING count(*) FILTER(WHERE state='approved' AND id IN ($3,$5))=2
 AND count(*) FILTER(WHERE id=$4 AND state='revoked' AND stopped_at IS NOT NULL)=1`, peer.ID, s.Agent, i.RequestID, late.RequestID, lost.RequestID).Scan(nil))
	if len(sent) != 1 || sent[0] != "requester/violet" {
		t.Fatal("unexpected disclosure")
	}
}
