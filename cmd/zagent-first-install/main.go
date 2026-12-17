// Trusted host only. Create a fresh quota sandbox and publish its first configuration.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"os"
	"time"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	agent := flag.String("agent", "", "new sandbox target")
	version := flag.Int64("version", 0, "expected desiredVersion")
	cpus := flag.Int64("cpus", 1, "CPU limit")
	memory := flag.Int64("memory", 512, "memory limit in MiB")
	disk := flag.Int64("disk", 0, "fresh quota volume size in MiB")
	flag.Parse()
	f := sandbox.FreehandInstaller{Socket: os.Getenv("ZAGENT_SOCKET"), Image: os.Getenv("ZAGENT_IMAGE"),
		Gateway: os.Getenv("ZAGENT_FREEHAND_GATEWAY"), Adapter: governance.FreehandAdapter, FrameworkVersion: "0.1.5"}
	if *version < 1 || f.Socket == "" || f.Image == "" || f.Gateway == "" {
		return errors.New("missing target, version or trusted deployment settings")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	db, err := pgx.Connect(ctx, "")
	if err != nil {
		return errors.New("database unavailable")
	}
	defer db.Close(ctx)
	var receipt sandbox.Installation
	tx, err := db.Begin(ctx)
	if err != nil {
		return errors.New("cannot start installation")
	}
	defer tx.Rollback(ctx)
	// Reject unbound users before Docker starts. InstallPaused locks and
	// rechecks authorization before publication. Never reuse a schedule row.
	tag, err := tx.Exec(ctx, `INSERT INTO sandbox_schedule(agent,active)
 SELECT a.id,true FROM gov_agents a WHERE a.id=$1 AND a.enabled
 AND (a.owner_id IS NOT NULL OR EXISTS (
   SELECT FROM oit_bindings b JOIN oit_agents o USING(agent)
   WHERE b.agent=a.id AND b.ledger=a.ledger AND b.operator=a.operator
     AND b.is_primary AND b.state='active' AND o.kind='user'
 ))
 FOR NO KEY UPDATE OF a`, *agent)
	if err != nil || tag.RowsAffected() != 1 {
		return errors.New("requires a new enabled target with applicable bindings")
	}
	err = f.FirstInstall(ctx, *agent, *cpus, *memory, *disk, func(private context.Context, id string) error {
		receipt, err = governance.InstallPaused(private, tx, f, *agent, id, *version)
		if err != nil {
			return errors.New("installation refused; check target, version and authorization")
		}
		if tx.Commit(private) != nil {
			return errors.New("commit unconfirmed; inspect target")
		}
		return nil
	})
	if err != nil {
		return err
	}
	var applied int64
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		v, err := governance.ReadConfiguration(ctx, tx, governance.Target{Agent: *agent})
		if err != nil {
			return err
		}
		applied = v.(governance.Configuration).AppliedVersion
		return nil
	})
	if err != nil || applied != receipt.InstalledVersion {
		return errors.New("applied version unconfirmed; inspect target")
	}
	if err := json.NewEncoder(os.Stdout).Encode(struct {
		sandbox.Installation
		Applied int64 `json:"appliedVersion"`
	}{receipt, applied}); err != nil {
		return errors.New("receipt unavailable")
	}
	return nil
}
