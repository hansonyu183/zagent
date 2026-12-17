	// #114's synthetic RPC policy and pinned target, independent of the
	// Freehand workspace. This is not an installation or migration.
	check(pgx.BeginFunc(ctx, r.Platform, func(tx pgx.Tx) error {
		if _, e := governance.SaveTemplate(ctx, tx, governance.Template{Name: "runtime", Rules: map[string]string{"tool:shell": "allow"}}); e != nil {
			return e
		}
		_, e := governance.Assign(ctx, tx, governance.Assignment{Scope: "department:test", Template: "runtime"})
		return e
	}))

	// Two recent conversations, a mixed summary and a separable one.
	clean, err := r.Inbox.SummarizeAB(ctx, b)
	check(err)
	recent := make([]freehand.Message, len(batch))
	for n, signed := range batch {
		check(json.Unmarshal(signed.Message, &recent[n]))
	}
	initial := []freehand.HistoryCopy{mixed, clean}
	_, err = r.Inbox.ProbeContext(ctx, recent, initial, "baseline")
	check(err)
	fmt.Println("held")
	var signal string
	if _, err = fmt.Scanln(&signal); err != nil || signal != "restricted" {
		t.Fatal("missing restriction")
	}

	check(pgx.BeginFunc(ctx, r.Platform, func(tx pgx.Tx) error {
		policies, e := governance.Policies(ctx, tx, []string{s.Agent})
		if e != nil || !policies[s.Agent].AllowsCall("shell") {
			return governance.Forbidden
		}
		return nil
	}))
	pi := r.Inbox
	pi.Command = rpc.Command(os.Getenv("ZAGENT_SOCKET"), os.Getenv("ZA49_TARGET"))
	handoff := func(target freehand.Inbox, summaries []freehand.HistoryCopy, want string) freehand.HistoryCopy {
		checked = nil
		result, e := target.ProbeContext(ctx, recent, summaries, want)
		check(e)
		if !slices.Contains(checked, "AB-1") || !slices.Contains(checked, "AB-2") {
			t.Fatal("missing current source check")
		}
		return result
	}
	progress := handoff(pi, initial, "pi-progress")
	handoff(r.Inbox, []freehand.HistoryCopy{mixed, progress}, "freehand-updated")
}
