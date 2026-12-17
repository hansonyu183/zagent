// Package recovery coordinates verified, encrypted restic snapshots on the host.
package recovery

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

var Invalid = errors.New("invalid recovery request")
var Conflict = errors.New("unsafe recovery state")
var snapshotID = regexp.MustCompile("^[0-9a-f]{64}$")

type Target struct{ Repo, PasswordFile string }
type Policy struct{ Every, Keep string }
type Config struct {
	Targets  []Target
	Assets   string
	Before   map[string]bool
	Schedule map[string]Policy
}
type Service struct {
	Config
	DB            *pgxpool.Pool
	Socket, Image string
}

func Load(path string, db *pgxpool.Pool) (*Service, error) {
	s := &Service{DB: db, Socket: os.Getenv("ZAGENT_SOCKET"), Image: os.Getenv("ZAGENT_IMAGE")}
	s.Schedule = map[string]Policy{"daily": {"1 day", "30d"}, "weekly": {"1 week", "84d"}, "monthly": {"1 month", "12m"}}
	data, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer data.Close()
	dec := json.NewDecoder(data)
	dec.DisallowUnknownFields()
	if dec.Decode(&s.Config) != nil || dec.Decode(new(any)) != io.EOF || len(s.Targets) == 0 || !filepath.IsAbs(s.Assets) {
		return nil, Invalid
	}
	for k, p := range s.Schedule {
		if (k != "daily" && k != "weekly" && k != "monthly") || p.Every == "" || p.Keep == "" {
			return nil, Invalid
		}
	}
	seen := map[string]bool{}
	for _, t := range s.Targets {
		if seen[t.Repo] || (!filepath.IsAbs(t.Repo) && !strings.HasPrefix(t.Repo, "s3:https://")) || !filepath.IsAbs(t.PasswordFile) {
			return nil, Invalid
		}
		seen[t.Repo] = true
		for _, other := range s.Targets {
			if under(other.Repo, t.PasswordFile) {
				return nil, Invalid
			}
		}
		if under(s.Assets, t.PasswordFile) || under(s.Assets, t.Repo) || under(t.Repo, s.Assets) {
			return nil, Invalid
		}
	}
	return s, nil
}

func under(root, file string) bool {
	rel, err := filepath.Rel(root, file)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

func (t Target) run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	info, err := os.Lstat(t.PasswordFile)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() < 32 {
		return nil, Invalid
	}
	cmd := exec.CommandContext(ctx, "restic", append([]string{"--repo", t.Repo, "--password-file", t.PasswordFile, "--no-cache"}, args...)...)
	cmd.Dir = dir
	return cmd.Output()
}

func digest(path string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(path, func(name string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return Invalid
		}
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q %d %d\n", strings.TrimPrefix(name, path), info.Mode(), info.Size())
		_, err = io.Copy(h, f)
		return err
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

func (t Target) restore(ctx context.Context, id, dir string) error {
	if !snapshotID.MatchString(id) {
		return Invalid
	}
	_, err := t.run(ctx, "", "restore", id, "--target", dir, "--verify")
	return err
}

type Receipt struct {
	ID    string `json:"snapshot_id"`
	Added int64  `json:"data_added"`
}

func (t Target) save(ctx context.Context, dir, kind, want string) (Receipt, error) {
	args := []string{"backup", ".", "--json", "--host", "zagent", "--group-by", "host,tags", "--tag", kind}
	if kind != "daily" {
		args = append(args, "--force")
	}
	out, err := t.run(ctx, dir, args...)
	if err != nil {
		return Receipt{}, err
	}
	var r Receipt
	lines := bufio.NewScanner(strings.NewReader(string(out)))
	for lines.Scan() {
		var line Receipt
		if json.Unmarshal(lines.Bytes(), &line) != nil {
			return r, Invalid
		}
		if line.ID != "" {
			r = line
		}
	}
	if err := lines.Err(); err != nil {
		return r, err
	}
	check, err := os.MkdirTemp("", "za-check-")
	if err != nil {
		return r, err
	}
	defer os.RemoveAll(check)
	if err = t.restore(ctx, r.ID, check); err != nil {
		return r, err
	}
	if kind == "archive" || kind == "handover" {
		if _, err = t.run(ctx, "", "check", "--read-data"); err != nil {
			return r, err
		}
	}
	got, err := digest(check)
	if err != nil || got != want {
		return r, errors.New("snapshot readback mismatch")
	}
	return r, nil
}

type Snapshot struct {
	ID   string    `json:"id"`
	Tags []string  `json:"tags"`
	Time time.Time `json:"time"`
}

func (t Target) list(ctx context.Context) ([]Snapshot, error) {
	data, err := t.run(ctx, "", "snapshots", "--json", "--host", "zagent")
	if err != nil {
		return nil, err
	}
	var items []Snapshot
	err = json.Unmarshal(data, &items)
	return items, err
}

func (t Target) expire(ctx context.Context, kind, keep string) error {
	_, err := t.run(ctx, "", "forget", "--host", "zagent", "--tag", kind, "--group-by", "host,tags", "--keep-within", keep, "--prune")
	return err
}
