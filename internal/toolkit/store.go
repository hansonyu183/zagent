package toolkit

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"time"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const Schema = `
CREATE TABLE IF NOT EXISTS tool_library(
 name text PRIMARY KEY, releases jsonb NOT NULL DEFAULT '{}', installs jsonb NOT NULL DEFAULT '{}');
CREATE TABLE IF NOT EXISTS tool_history(
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, at timestamptz NOT NULL DEFAULT now(),
 tool text NOT NULL, agent text NOT NULL, action text NOT NULL, version text NOT NULL, outcome text NOT NULL);`

type Library struct {
	DB            *pgxpool.Pool
	Runtime       Runtime
	DirectoryFile string
}
type Command struct {
	Tool    string   `json:"tool"`
	Version string   `json:"version"`
	Action  string   `json:"action"`
	Mode    string   `json:"mode"`
	Targets []string `json:"targets"`
}
type State struct {
	Releases map[string]string  `json:"releases"`
	Installs map[string]Install `json:"installs"`
}
type Event struct {
	At      time.Time `json:"at"`
	Tool    string    `json:"tool"`
	Agent   string    `json:"agent"`
	Action  string    `json:"action"`
	Version string    `json:"version"`
	Outcome string    `json:"outcome"`
}

func history(ctx context.Context, tx pgx.Tx, tool, agent, action, version string, err error) error {
	outcome := "ok"
	if err != nil {
		outcome = err.Error()
	}
	_, e := tx.Exec(ctx, "INSERT INTO tool_history(tool,agent,action,version,outcome) VALUES($1,$2,$3,$4,$5)", tool, agent, action, version, outcome)
	return e
}

func (l Library) History(ctx context.Context) ([]Event, error) {
	rows, err := l.DB.Query(ctx, "SELECT at,tool,agent,action,version,outcome FROM tool_history ORDER BY id DESC LIMIT 200")
	if err != nil {
		return nil, unavailable
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Event])
}

func (l Library) Status(ctx context.Context, tool string) (State, error) {
	var s State
	err := l.DB.QueryRow(ctx, "SELECT releases,installs FROM tool_library WHERE name=$1", tool).Scan(&s.Releases, &s.Installs)
	return s, err
}

// Both private HTTP tools run the same isolated digest program.
func packagePath(tool, version string) string {
	if tool == "openapi" {
		tool = Nextcloud
	}
	return "packages/" + tool + "/" + version
}
func packaged(tool, version string) bool {
	info, err := fs.Stat(packages, packagePath(tool, version))
	return err == nil && info.Mode().IsRegular()
}

func (s State) requestable(tool string) bool {
	for version := range s.Releases {
		if packaged(tool, version) {
			return true
		}
	}
	return false
}

func release(tool, version string) (string, string, error) {
	data, err := packages.ReadFile(packagePath(tool, version))
	if err != nil {
		return "", "", invalid
	}
	return string(data), fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func next(c Command, i Install) (Install, error) {
	if c.Action == "deploy" {
		if (c.Tool == Nextcloud || c.Tool == "openapi") && c.Mode != "private" {
			return i, invalid
		}
		if c.Version == "" {
			return i, invalid
		}
		if i.Version != "" || (c.Mode != "sandbox" && c.Mode != "private" && c.Mode != "shared") {
			return i, conflict
		}
		return Install{Version: c.Version, Mode: c.Mode, Enabled: true}, nil
	}
	if i.Version == "" {
		return i, conflict
	}
	switch c.Action {
	case "upgrade", "rollback":
		version := c.Version
		if c.Action == "rollback" {
			version = i.Previous
		}
		if i.Locked || version == "" || version == i.Version {
			return i, conflict
		}
		i.Previous, i.Version = i.Version, version
		i.Container = ""
	case "lock":
		i.Locked = true
	case "unlock":
		i.Locked = false
	case "enable":
		i.Enabled = true
	case "disable":
		i.Enabled = false
	case "grant":
		i.Granted = true
	case "revoke":
		i.Granted = false
	case "uninstall":
		return Install{}, nil
	default:
		return i, invalid
	}
	return i, nil
}

// A release is prepared alongside the current one. Only the committed snapshot
// routes calls. FOR SHARE lets concurrent calls finish before a version switch.
func (l Library) Apply(ctx context.Context, c Command) (result error) {
	if !identifier.MatchString(c.Tool) || !identifier.MatchString(c.Action) || (c.Version != "" && !identifier.MatchString(c.Version)) {
		return invalid
	}
	tx, err := l.DB.Begin(ctx)
	if err != nil {
		return unavailable
	}
	var cleanup []Install
	defer func() {
		tx.Rollback(context.Background())
		if len(cleanup) > 0 {
			if e := l.retire(c.Tool, cleanup); e != nil {
				result = e
			}
		}
	}()

	if c.Action == "register" {
		_, hash, err := release(c.Tool, c.Version)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO tool_library(name,releases) VALUES($1,jsonb_build_object($2::text,$3::text))
 ON CONFLICT(name) DO UPDATE SET releases=tool_library.releases||excluded.releases
 WHERE NOT tool_library.releases ? $2`, c.Tool, c.Version, hash)
		if err != nil {
			return unavailable
		}
		if tag.RowsAffected() == 0 {
			return conflict
		}
		if history(ctx, tx, c.Tool, "", c.Action, c.Version, nil) != nil {
			return unavailable
		}
		return tx.Commit(ctx)
	}
	var s State
	if err = tx.QueryRow(ctx, "SELECT releases,installs FROM tool_library WHERE name=$1 FOR UPDATE", c.Tool).Scan(&s.Releases, &s.Installs); err != nil {
		return err
	}
	d, err := readDirectory(l.DirectoryFile)
	if err != nil {
		return err
	}
	policies, err := governance.Policies(ctx, tx, slices.Collect(maps.Keys(d)))
	if err != nil {
		return unavailable
	}
	for id, policy := range policies {
		p := d[id]
		p.policy = policy
		d[id] = p
	}
	ids, err := d.resolve(c.Targets)
	if err != nil {
		return err
	}

	updated, staged, obsolete, err := l.stage(ctx, c, s, d, ids)
	// On database failure the deferred cleanup checks committed references
	// under lock before removing any prepared artifact.
	cleanup = staged
	if err == nil {
		if _, e := tx.Exec(ctx, "UPDATE tool_library SET installs=$2 WHERE name=$1", c.Tool, updated); e != nil {
			return unavailable
		}
	}
	for _, agent := range ids {
		version := updated[agent].Version
		if err != nil {
			version = c.Version
		} else if version == "" {
			version = s.Installs[agent].Version
		}
		if history(ctx, tx, c.Tool, agent, c.Action, version, err) != nil {
			return unavailable
		}
	}
	if tx.Commit(ctx) != nil {
		return unavailable
	}
	if err == nil {
		cleanup = obsolete
	}
	return err
}

func (l Library) stage(ctx context.Context, c Command, s State, d Directory, ids []string) (map[string]Install, []Install, []Install, error) {
	updated := maps.Clone(s.Installs)
	programs := map[string]string{}
	shared := map[string]string{}
	notChecked := map[string]bool{}
	for _, i := range s.Installs {
		if i.Mode == "shared" {
			shared[i.Version] = i.Container
			notChecked[i.Version] = true
		}
	}
	var staged, obsolete []Install
	var err error
	for _, agent := range ids {
		old := s.Installs[agent]
		var i Install
		i, err = next(c, old)
		if err != nil {
			break
		}
		if old.Version != "" && old.Version != i.Version {
			obsolete = append(obsolete, old)
		}
		if i.Version == "" {
			delete(updated, agent)
			continue
		}
		if c.Action == "grant" || old.Version != i.Version {
			p := d[agent]
			if !p.allows(c.Tool) || c.Tool == Nextcloud && !p.NextcloudWriter.configured(agent) {
				err = denied
				break
			}
		}
		if old.Version != i.Version {
			program, ok := programs[i.Version]
			if !ok {
				var hash string
				var e error
				program, hash, e = release(c.Tool, i.Version)
				if e != nil || hash != s.Releases[i.Version] {
					err = invalid
					break
				}
				programs[i.Version] = program
			}
			if i.Mode == "shared" && shared[i.Version] != "" {
				i.Container = shared[i.Version]
				if notChecked[i.Version] {
					_, err = l.Runtime.execute(ctx, c.Tool, i, "health", s.Releases[i.Version])
					delete(notChecked, i.Version)
				}
			} else {
				i, err = l.Runtime.prepare(ctx, c.Tool, agent, i, program, s.Releases[i.Version])
				if i.Container != "" {
					staged = append(staged, i)
				}
				if i.Mode == "shared" {
					shared[i.Version] = i.Container
				}
			}
			if err != nil {
				break
			}
		}
		updated[agent] = i
	}
	return updated, staged, obsolete, err
}

// Recheck references under the same package lock, including users of a shared instance.
func (l Library) retire(tool string, candidates []Install) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tx, err := l.DB.Begin(ctx)
	if err != nil {
		return unavailable
	}
	defer tx.Rollback(ctx)
	var active map[string]Install
	if tx.QueryRow(ctx, "SELECT installs FROM tool_library WHERE name=$1 FOR UPDATE", tool).Scan(&active) != nil {
		return unavailable
	}
	seen := map[string]bool{}
	for _, i := range active {
		seen[i.Container+"/"+i.Version] = true
	}
	var cleanupErr error
	for _, i := range candidates {
		key := i.Container + "/" + i.Version
		if seen[key] {
			continue
		}
		seen[key] = true
		if err = l.Runtime.remove(ctx, tool, i); err != nil {
			cleanupErr = err
			if history(ctx, tx, tool, "", "cleanup", i.Version, err) != nil {
				return unavailable
			}
		}
	}
	if tx.Commit(ctx) != nil {
		return unavailable
	}
	return cleanupErr
}
