	// Install the requester on its own quota volume in this platform.
	t.Chdir(os.Getenv("ZA44_ROOT"))
	check(commit(func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sandbox.Schema)
		check(err)
		_, err = governance.SaveTemplate(ctx, tx, governance.Template{Name: "runtime", Rules: map[string]string{"tool:shell": "allow"}})
		check(err)
		_, err = governance.Assign(ctx, tx, governance.Assignment{Scope: "agent:" + peer.ID, Template: "runtime"})
		check(err)
		_, err = governance.SaveKey(ctx, tx, governance.Key{ID: "local", Provider: "script", Account: "test", Secret: "synthetic"})
		check(err)
		_, err = governance.Configure(ctx, tx, governance.Model{Agent: peer.ID, Key: "local", Model: "probe", Rate: 2})
		check(err)
		_, err = governance.SaveFramework(ctx, tx, governance.FrameworkEdit{Agent: peer.ID, Framework: "pi", Native: json.RawMessage("{}"), Expected: new(int64)})
		return err
	}))
	first := exec.CommandContext(ctx, os.Getenv("ZA49_FIRST"), "-agent", peer.ID, "-version", "1", "-disk", "256")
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
	check(exec.CommandContext(ctx, "docker", "exec", box, "touch", "/workspace/check-history").Run())
	checkInput := func() {
		log, err := exec.CommandContext(ctx, "docker", "exec", box, "cat", "/workspace/collab.calls").Output()
		check(err)
		if string(log) != "color\n" {
			t.Fatal("expected a single color-only input")
		}
	}
	deliver := func(hit heldTurn) error {
		current, err := other.Current(ctx, "read", m.MessageID, m.ConversationID)
		check(err)
		if current != requester {
			t.Fatal("requester changed during withdrawal probe")
		}
		before := len(sent)
		if err := release(hit, current.Agent); err != nil {
			return err
		}
		// Only the committed projection goes to the installed requester.
		if len(sent) != before+1 {
			t.Fatal("missing release")
		}
		color, ok := strings.CutPrefix(sent[before], current.Agent+"/")
		if !ok {
			t.Fatal("wrong recipient")
		}
		reply, err := freehand.RunTask(ctx, freehandhost.Command(r.Platform)(ctx, current.Agent), color)
		check(err)
		if reply != "received" {
			t.Fatal("missing Pi receipt")
		}
		return nil
	}
