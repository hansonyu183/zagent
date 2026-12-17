package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"strings"
	"unicode"
	"unicode/utf8"
)

//go:embed contracts.py
var consumer string

// One serial stream per host. Cache the verified adapter contract only, never
// the operator's catalog, token or authorization decision.
type release struct {
	Purchase []struct {
		Tool      string
		Resources []string
	}
	Reads                                                   []struct{ Tool, Module, Resource, Operation string }
	Payables                                                struct{ Tool, Revision, Route string }
	Revision, Version, Model, Module, Tool, Object, Voucher string
	BrowserReads                                            map[string][]string
	Limit                                                   int
}

func (r *release) sync(ctx context.Context) error {
	repo := os.Getenv("OIT_RELEASE_REPO")
	if repo == "" {
		return errors.New("missing release repository")
	}
	run := func(name string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = repo
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1"}
		return cmd.Output()
	}
	raw, err := run("git", "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return err
	}
	revision := strings.TrimSpace(string(raw))
	if revision == r.Revision {
		return nil
	}
	data, err := run("python3", "-I", "-c", consumer, revision)
	if err != nil {
		return err
	}
	var fresh release
	if err = json.Unmarshal(data, &fresh); err != nil {
		return err
	}
	fresh.Revision = revision
	*r = fresh
	log.Printf("OIT release %s contract %s", r.Revision, r.Version)
	return nil
}

func (r release) validNumber(n string) bool {
	return n != "" && n != "." && n != ".." && strings.TrimSpace(n) == n &&
		utf8.RuneCountInString(n) <= r.Limit && strings.IndexFunc(n, unicode.IsControl) < 0
}
