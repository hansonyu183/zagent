// Trusted host only. Publish a governed runtime on a new or explicitly stopped sandbox.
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
	agent := flag.String("agent", "", "sandbox target")
	version := flag.Int64("version", 0, "expected desiredVersion")
	cpus := flag.Int64("cpus", 1, "CPU limit")
	memory := flag.Int64("memory", 512, "memory limit in MiB")
	disk := flag.Int64("disk", 0, "fresh quota volume size in MiB")
	update := flag.Bool("update-stopped", false, "update an installed, stopped sandbox in place")
	resume := flag.Bool("resume-staged", false, "reload an interrupted, stopped Freehand stage")
	flag.Parse()
	if *update && *resume {
		return errors.New("choose one update mode")
	}
	if *update || *resume {
		flag.Visit(func(v *flag.Flag) {
			switch v.Name {
			case "cpus", "memory", "disk":
				log.Fatal("resource flags require first installation")
			}
		})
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
	// Lock governance before scheduling, in the same order as message admission.
	if governance.LockInstallTarget(ctx, tx, *agent) != nil {
		return errors.New("requires an enabled target with applicable bindings")
	}
	f, err := governance.DesiredDeployment(ctx, tx, *agent, *version)
	if err != nil || *version < 1 || f.Socket == "" || f.Image == "" || f.Gateway == "" {
		return errors.New("missing target, version or trusted deployment settings")
	}
	install := func(private context.Context, id string) error {
		receipt, err = governance.InstallPaused(private, tx, f, *agent, id, *version)
		if err != nil {
			return errors.New("installation refused; check target, version and authorization")
		}
		return nil
	}
	confirm := func(ctx context.Context, tx pgx.Tx) error {
		v, err := governance.ReadConfiguration(ctx, tx, governance.Target{Agent: *agent})
		if err != nil || v.(governance.Configuration).AppliedVersion != receipt.InstalledVersion {
			return errors.New("applied version unconfirmed; inspect target")
		}
		return governance.LockInstallTarget(ctx, tx, *agent)
	}
	if *update || *resume {
		if *resume && f.RPC != "" {
			return errors.New("staged recovery requires Freehand")
		}
		var id string
		err = tx.QueryRow(ctx, `SELECT g.container_id FROM gov_loads g
 JOIN sandbox_installations i USING(agent,container_id,version,digest)
 WHERE g.agent=$1 AND (g.version<$2 OR ($3 AND g.version=$2))`, *agent, *version, *resume).Scan(&id)
		if err != nil {
			return errors.New("requires matching prior installation and applicable version")
		}
		err = f.UpdateStopped(ctx, tx, *agent, id, *resume, install, confirm)
	} else {
		if _, err = tx.Exec(ctx, "INSERT INTO sandbox_schedule(agent,active) VALUES($1,true)", *agent); err != nil {
			return errors.New("requires a new target")
		}
		err = f.FirstInstall(ctx, *agent, *cpus, *memory, *disk, func(private context.Context, id string) error {
			if err := install(private, id); err != nil {
				return err
			}
			if tx.Commit(private) != nil {
				return errors.New("commit unconfirmed; inspect target")
			}
			return nil
		})
		if err == nil {
			err = pgx.BeginFunc(ctx, db, func(read pgx.Tx) error { return confirm(ctx, read) })
		}
	}
	if err != nil {
		return err
	}
	if err := json.NewEncoder(os.Stdout).Encode(struct {
		sandbox.Installation
		Applied int64 `json:"appliedVersion"`
	}{receipt, receipt.InstalledVersion}); err != nil {
		return errors.New("receipt unavailable")
	}
	return nil
}
