package governance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

type Instruction struct {
	Scope   string `json:"scope"`
	Content string `json:"content"`
	Version int64  `json:"version"`
}

type EditInstruction struct {
	Scope    string  `json:"scope"`
	Content  *string `json:"content"`
	Expected *int64  `json:"expectedVersion"`
}

func ReadInstruction(ctx context.Context, tx pgx.Tx, q Scope) (any, error) {
	if !validScope(q.Scope) {
		return nil, Invalid
	}
	v := Instruction{Scope: q.Scope}
	err := tx.QueryRow(ctx, "SELECT content,version FROM gov_instructions WHERE scope=$1", q.Scope).Scan(&v.Content, &v.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, nil
	}
	return v, err
}

func SaveInstruction(ctx context.Context, tx pgx.Tx, q EditInstruction) (any, error) {
	if !validScope(q.Scope) || q.Content == nil || strings.ContainsRune(*q.Content, 0) || q.Expected == nil || *q.Expected < 0 {
		return nil, Invalid
	}
	v := Instruction{Scope: q.Scope, Content: *q.Content}
	var err error
	if *q.Expected == 0 {
		err = tx.QueryRow(ctx, "INSERT INTO gov_instructions(scope,content,version) VALUES($1,$2,1) RETURNING version", q.Scope, q.Content).Scan(&v.Version)
	} else {
		err = tx.QueryRow(ctx, "UPDATE gov_instructions SET content=$2,version=version+1 WHERE scope=$1 AND version=$3 RETURNING version", q.Scope, q.Content, q.Expected).Scan(&v.Version)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Conflict
	}
	return v, err
}

type FrameworkEdit struct {
	Agent     string          `json:"agent"`
	Framework string          `json:"framework"`
	Native    json.RawMessage `json:"native"`
	Expected  *int64          `json:"expectedVersion"`
}

type Configuration struct {
	Agent          string          `json:"agent"`
	Framework      string          `json:"framework"`
	AppliedVersion int64           `json:"appliedVersion,omitempty"`
	DesiredVersion int64           `json:"desiredVersion"`
	Digest         string          `json:"digest"`
	Model          string          `json:"model"`
	Instructions   []Instruction   `json:"instructions"`
	Native         json.RawMessage `json:"native"`
	snapshot       json.RawMessage
}

const FreehandAdapter = "adapters/freehand/runtime.py"

// Deployment selects only host-controlled settings. The framework comes from
// the locked governance revision, never a channel or sandbox.
func Deployment(framework string) sandbox.FreehandInstaller {
	f := sandbox.FreehandInstaller{Socket: os.Getenv("ZAGENT_SOCKET")}
	switch framework {
	case "freehand":
		f.Image = os.Getenv("ZAGENT_IMAGE")
		f.Adapter = FreehandAdapter
		f.Gateway = os.Getenv("ZAGENT_FREEHAND_GATEWAY")
		f.FrameworkVersion = "0.1.5"
	case "codex", "pi":
		f.RPC = framework
		f.Image = os.Getenv("ZAGENT_" + strings.ToUpper(framework) + "_IMAGE")
		f.Adapter = "adapters/rpc/runtime.py"
		f.Gateway = os.Getenv("ZAGENT_RPC_GATEWAY")
		if framework == "codex" {
			f.FrameworkVersion = "0.177.1"
		} else {
			f.FrameworkVersion = "1.10.0"
		}
	}
	return f
}

func (c *Configuration) validate(ctx context.Context, tx pgx.Tx) error {
	f := Deployment(c.Framework)
	gateway := f.Gateway
	if gateway == "" {
		return Conflict
	}
	snapshot := map[string]any{"model": c.Model, "gateway": gateway, "department": ""}
	if f.RPC == "" {
		snapshot["native"] = c.Native
	} else {
		var native map[string]json.RawMessage
		if json.Unmarshal(c.Native, &native) != nil || native == nil || len(native) != 0 {
			return Invalid
		}
		// Keep the policy used for admission stable through the schedule operation.
		if _, err := tx.Exec(ctx, "LOCK TABLE gov_assignments, gov_templates IN SHARE MODE"); err != nil {
			return err
		}
		policies, err := Policies(ctx, tx, []string{c.Agent})
		if err != nil {
			return err
		}
		if !policies[c.Agent].AllowsCall("shell") {
			return Forbidden
		}
		snapshot["shell"] = "allow"
	}
	for _, i := range c.Instructions {
		level, _, _ := strings.Cut(i.Scope, ":")
		snapshot[level] = i.Content
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-I", f.Adapter, "--validate", c.Model, gateway)
	cmd.Stdin = bytes.NewReader(raw)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	out, err := cmd.Output()
	var result struct {
		Type, Digest string
		Valid        bool
		Loaded       *bool
	}
	if json.Unmarshal(out, &result) != nil || result.Type != "configuration" {
		return errors.New("framework validator unavailable")
	}
	if err != nil || !result.Valid || result.Loaded == nil || *result.Loaded || len(result.Digest) != 64 {
		return Invalid
	}
	c.snapshot = raw
	c.Digest = result.Digest
	return nil
}

func SaveFramework(ctx context.Context, tx pgx.Tx, q FrameworkEdit) (any, error) {
	if Deployment(q.Framework).Adapter == "" || q.Expected == nil || *q.Expected < 0 || len(q.Native) == 0 {
		return nil, Invalid
	}
	return resolve(ctx, tx, q.Agent, &q)
}

func ReadConfiguration(ctx context.Context, tx pgx.Tx, q Target) (any, error) {
	c, err := resolve(ctx, tx, q.Agent, nil)
	if err != nil {
		return nil, err
	}
	var id string
	err = tx.QueryRow(ctx, "SELECT container_id FROM gov_loads WHERE agent=$1 AND version=$2 AND digest=$3", q.Agent, c.DesiredVersion, c.Digest).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if current, code := sandbox.OwnedID(ctx, os.Getenv("ZAGENT_SOCKET"), q.Agent); code == 200 && current == id {
		c.AppliedVersion = c.DesiredVersion
	}
	return c, nil
}

// The Agent row serializes all frameworks. Older per-framework settings
// remain stored, but only the newest revision can be installed.
const currentFramework = `SELECT framework,native,version,digest FROM gov_frameworks
 WHERE agent=$1 ORDER BY version DESC LIMIT 1`

// DesiredDeployment is called with the Agent locked before any Docker change.
func DesiredDeployment(ctx context.Context, tx pgx.Tx, agent string, version int64) (sandbox.FreehandInstaller, error) {
	var framework string
	err := tx.QueryRow(ctx, "SELECT framework FROM ("+currentFramework+") active WHERE version=$2", agent, version).Scan(&framework)
	if err != nil {
		return sandbox.FreehandInstaller{}, err
	}
	return Deployment(framework), nil
}

// Serialize the per-Agent revision. Lock even absent instruction scopes against
// concurrent insertions until configuration and its audit record commit.
func resolve(ctx context.Context, tx pgx.Tx, agent string, edit *FrameworkEdit) (Configuration, error) {
	c := Configuration{Agent: agent}
	var department string
	err := tx.QueryRow(ctx, "SELECT department FROM gov_agents WHERE id=$1 FOR NO KEY UPDATE", agent).Scan(&department)
	if err != nil {
		return c, err
	}
	err = tx.QueryRow(ctx, `SELECT `+currentModel+` FROM gov_models m JOIN gov_keys k ON m.key_id=k.id
 WHERE m.agent=$1 AND k.sealed IS NOT NULL FOR SHARE OF m,k`, agent).Scan(&c.Model)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, Conflict
	}
	if err != nil {
		return c, err
	}
	if _, err = tx.Exec(ctx, "LOCK TABLE gov_instructions IN SHARE MODE"); err != nil {
		return c, err
	}
	rows, err := tx.Query(ctx, `SELECT s.scope,coalesce(content,''),coalesce(version,0)
 FROM unnest($1::text[]) WITH ORDINALITY s(scope,n) LEFT JOIN gov_instructions USING(scope) ORDER BY n`, scopes(agent, department))
	if err != nil {
		return c, err
	}
	c.Instructions, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Instruction])
	if err != nil {
		return c, err
	}
	err = tx.QueryRow(ctx, currentFramework, agent).Scan(&c.Framework, &c.Native, &c.DesiredVersion, &c.Digest)
	if err != nil && (!errors.Is(err, pgx.ErrNoRows) || edit == nil) {
		return c, err
	}
	if edit != nil && *edit.Expected != c.DesiredVersion {
		return c, Conflict
	}
	// A framework switch always advances the Agent revision, even for identical RPC snapshots.
	if err == nil && (edit == nil || edit.Framework == c.Framework) {
		// RPC accepts only an empty native object. Validate the submitted
		// object in the same pass that checks for external revision drift.
		rpcEdit := edit != nil && c.Framework != "freehand"
		if rpcEdit {
			c.Native = edit.Native
		}
		old := c.Digest
		if err = c.validate(ctx, tx); err != nil {
			return c, err
		}
		if c.Digest != old {
			if edit != nil {
				return c, Conflict
			}
			c.DesiredVersion++
		} else if edit == nil || rpcEdit {
			return c, nil
		}
	}
	if edit != nil {
		old, framework := c.Digest, c.Framework
		c.Framework = edit.Framework
		c.Native = edit.Native
		if err = c.validate(ctx, tx); err != nil {
			return c, err
		}
		if c.Framework == framework && c.Digest == old {
			return c, nil
		}
		c.DesiredVersion++
	}
	_, err = tx.Exec(ctx, `INSERT INTO gov_frameworks VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(agent,framework) DO UPDATE SET native=$3,version=$4,digest=$5`, agent, c.Framework, c.Native, c.DesiredVersion, c.Digest)
	return c, err
}

func (i Instruction) AuditStatus() string {
	return fmt.Sprintf("scope=%x version=%d", sha256.Sum256([]byte(i.Scope)), i.Version)
}

func (c Configuration) AuditStatus() string {
	return fmt.Sprintf("agent=%x framework=%s desired=%d digest=%s", sha256.Sum256([]byte(c.Agent)), c.Framework, c.DesiredVersion, c.Digest)
}

// Applied locks the current governance revision and requires a matching
// load receipt on the owned container. Also check installation under the schedule lock.
func Applied(ctx context.Context, tx pgx.Tx, agent string) (Configuration, error) {
	value, err := ReadConfiguration(ctx, tx, Target{Agent: agent})
	if err != nil {
		return Configuration{}, err
	}
	c := value.(Configuration)
	if c.AppliedVersion == 0 {
		return Configuration{}, Conflict
	}
	return c, nil
}
