	// #69 starts with the online buyer already bound. Associate that
	// existing identity in governance for the normal first installer.
	commit := func(fn func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, r.Platform, fn) }
	dir := governance.Directory{Identities: service}
	check(commit(func(tx pgx.Tx) error {
		enabled := false
		q := governance.Activation{Agent: s.Agent, Enabled: &enabled}
		_, err := dir.Activate(ctx, tx, q)
		check(err)
		_, err = dir.Associate(ctx, tx, governance.Association{Agent: s.Agent, Ledger: s.Ledger, Operator: s.Operator})
		check(err)
		enabled = true
		_, err = dir.Activate(ctx, tx, q)
		return err
	}))
	t.Chdir(os.Getenv("ZA44_ROOT"))
	check(commit(func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sandbox.Schema)
		check(err)
		_, err = governance.SaveTemplate(ctx, tx, governance.Template{Name: "runtime", Rules: map[string]string{"tool:shell": "allow"}})
		check(err)
		_, err = governance.Assign(ctx, tx, governance.Assignment{Scope: "department:test", Template: "runtime"})
		check(err)
		_, err = governance.SaveKey(ctx, tx, governance.Key{ID: "local", Provider: "script", Account: "test", Secret: "synthetic"})
		check(err)
		_, err = governance.Configure(ctx, tx, governance.Model{Agent: s.Agent, Key: "local", Model: "probe", Rate: 2})
		check(err)
		_, err = governance.SaveFramework(ctx, tx, governance.FrameworkEdit{Agent: s.Agent, Framework: "pi", Native: json.RawMessage("{}"), Expected: new(int64)})
		return err
	}))
	first := exec.CommandContext(ctx, os.Getenv("ZA49_FIRST"), "-agent", s.Agent, "-version", "1", "-disk", "256")
	first.Env = append(os.Environ(), "PGDATABASE="+os.Getenv("ZA39_DATABASE"))
	first.Stderr = os.Stderr
	raw, err := first.Output()
	check(err)
	var installed sandbox.Installation
	check(json.Unmarshal(raw, &installed))
	box := installed.ContainerID
	defer func() { check(exec.Command("docker", "rm", "-fv", box).Run()) }()
	network, err := exec.CommandContext(ctx, "docker", "inspect", "-f", "{{.HostConfig.NetworkMode}}", box).Output()
	check(err)
	if box == os.Getenv("ZA40_INBOX_BOX") || strings.TrimSpace(string(network)) != "none" {
		t.Fatal("requester not isolated")
	}
	check(exec.CommandContext(ctx, "docker", "exec", box, "touch", "/workspace/check-context").Run())

	// Two recent conversations, a mixed summary and a separable one.
	clean, err := r.Inbox.SummarizeAB(ctx, b)
	check(err)
	recent := make([]freehand.Message, len(batch))
	for n, signed := range batch {
		check(json.Unmarshal(signed.Message, &recent[n]))
	}
	initial := []freehand.HistoryCopy{mixed, clean}
	_, err = r.Inbox.HandoffAB(ctx, recent, initial...)
	check(err)
	fmt.Println("held")
	var signal string
	if _, err = fmt.Scanln(&signal); err != nil || signal != "restricted" {
		t.Fatal("missing restriction")
	}

	var target governance.Configuration
	check(commit(func(tx pgx.Tx) error {
		value, e := governance.ReadConfiguration(ctx, tx, governance.Target{Agent: s.Agent})
		if e == nil {
			target = value.(governance.Configuration)
		}
		return e
	}))
	handoff := func(c governance.Configuration, messages []freehand.Message) (freehand.HistoryCopy, error) {
		return freehandhost.HandoffAB(ctx, r.Platform, r.Inbox, c, messages, initial...)
	}
	stale := target
	stale.AppliedVersion++
	if _, e := handoff(stale, recent); e == nil {
		t.Fatal("wrong version admitted")
	}
	changed := recent[0]
	// A plain message with an invalid entry can encode the bytes of
	// a signed AB message. The receiver and handoff must reject it.
	doc := changed.Context.Document
	changed.Text = strings.Join([]string{changed.Entry, doc.Ledger, doc.Type, doc.Number, changed.Text}, "\x00")
	changed.Entry = "oit.ab.v1"
	changed.Context.Document = nil
	if changed.Fingerprint() != recent[0].Fingerprint() {
		t.Fatal("invalid domain test fixture")
	}
	if _, e := handoff(target, []freehand.Message{changed}); e == nil {
		t.Fatal("invalid entry admitted")
	}
	changed = recent[0]
	changed.Text += "changed"
	if _, e := handoff(target, []freehand.Message{changed}); e == nil {
		t.Fatal("wrong question admitted")
	}
	checkSources := func() {
		if !slices.Contains(checked, "AB-1") || !slices.Contains(checked, "AB-2") {
			t.Fatal("missing current source check")
		}
	}
	checked = nil
	progress, err := handoff(target, recent)
	check(err)
	checkSources()
	data, err := exec.CommandContext(ctx, "docker", "exec", box, "cat", "/workspace/context.calls").Output()
	check(err)
	check(os.WriteFile(os.Getenv("PGHOST")+"/pi.calls", data, 0600))
	// Exercise the return adapter in the isolated source fixture. No
	// platform switch or workspace migration is implied by this call.
	checked = nil
	_, err = r.Inbox.HandoffAB(ctx, recent, mixed, progress)
	check(err)
	checkSources()
}
