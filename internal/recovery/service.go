package recovery

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/internal/scheduler"

	"github.com/jackc/pgx/v5"
)

//go:embed schema.sql
var schema string

func (s *Service) Setup(ctx context.Context) error {
	if s.Socket == "" || s.Image == "" {
		return Invalid
	}
	_, err := s.DB.Exec(ctx, scheduler.Schema+schema)
	return err
}

type Request struct {
	Agent, Snapshot, Confirm, Reason string
	Target                           int
}

// All destructive transitions and retention jobs share a database lock.
// The snapshot and readback occur before removal, outside any transaction
// that could undo the original governance decision to disable an Agent.
func (s *Service) Run(ctx context.Context, action string, q Request) (any, error) {
	if q.Target < 0 || q.Target >= len(s.Targets) || q.Agent != "" && !sandbox.ValidAgentID(q.Agent) {
		return nil, Invalid
	}
	conn, err := s.DB.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	var locked bool
	if err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtext('zagent-recovery'))").Scan(&locked); err != nil {
		return nil, err
	}
	if !locked {
		return nil, Conflict
	}
	defer conn.Exec(context.Background(), "SELECT pg_advisory_unlock(hashtext('zagent-recovery'))")
	if action == "before" && q.Reason == "handover" {
		action = "handover"
	}
	switch action {
	case "list":
		return s.Targets[q.Target].list(ctx)
	case "manual", "daily", "weekly", "monthly", "handover":
		if action == "handover" && q.Agent == "" {
			return nil, Invalid
		}
		if action != "manual" && action != "handover" && q.Agent != "" {
			return nil, Invalid
		}
		return s.backup(ctx, action, q.Agent)
	case "before":
		switch q.Reason {
		case "framework", "upgrade", "rebuild", "restore", "destroy":
		default:
			return nil, Invalid
		}
		if s.Before[q.Reason] {
			return s.backup(ctx, "manual", q.Agent)
		}
		return nil, nil
	case "forget":
		t := s.Targets[q.Target]
		items, err := t.list(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if item.ID == q.Snapshot && len(item.Tags) == 1 && item.Tags[0] == "manual" {
				_, err = t.run(ctx, "", "forget", item.ID, "--prune")
				return nil, err
			}
		}
		return nil, Conflict
	case "tick":
		return nil, s.tick(ctx)
	}
	if q.Agent == "" {
		return nil, Invalid
	}
	switch action {
	case "status":
		var phase string
		err := s.DB.QueryRow(ctx, "SELECT coalesce((SELECT phase FROM sandbox_holds WHERE agent=$1),'unheld')", q.Agent).Scan(&phase)
		return phase, err
	case "archive", "destroy":
		return s.release(ctx, action, q.Agent)
	case "restore":
		return nil, s.restoreAgent(ctx, q)
	case "impact", "delete":
		return s.purge(ctx, action, q)
	}
	return nil, Invalid
}

func (s *Service) backup(ctx context.Context, kind, agent string) ([]Receipt, error) {
	dir, err := os.MkdirTemp("", "za-stage-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err = s.capture(ctx, dir, kind, agent); err != nil {
		return nil, err
	}
	sum, err := digest(dir)
	if err != nil {
		return nil, err
	}
	var receipts []Receipt
	for _, t := range s.Targets {
		r, err := t.save(ctx, dir, kind, sum)
		if err != nil {
			return nil, err
		}
		receipts = append(receipts, r)
	}
	_, err = s.DB.Exec(ctx, "INSERT INTO recovery_log(kind,agent,receipts) VALUES($1,$2,$3)", kind, agent, receipts)
	return receipts, err
}

func (s *Service) tick(ctx context.Context) error {
	rows, err := s.DB.Query(ctx, "SELECT agent FROM sandbox_holds WHERE phase='pending'")
	if err != nil {
		return err
	}
	agents, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	var failures []error
	for _, a := range agents {
		_, err := s.release(ctx, "archive", a)
		if err != nil {
			_, _ = s.DB.Exec(ctx, "UPDATE sandbox_holds SET phase='failed' WHERE agent=$1 AND phase='pending'", a)
			failures = append(failures, err)
		}
	}
	for kind, p := range s.Schedule {
		var due bool
		if err := s.DB.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM recovery_log WHERE kind=$1 AND at>now()-$2::interval)`, kind, p.Every).Scan(&due); err != nil {
			return err
		}
		if !due {
			continue
		}
		if _, err := s.backup(ctx, kind, ""); err != nil {
			failures = append(failures, err)
			continue
		}
		for _, t := range s.Targets {
			err := t.expire(ctx, kind, p.Keep)
			if err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}

func (s *Service) release(ctx context.Context, action, agent string) (any, error) {
	var phase string
	if err := s.DB.QueryRow(ctx, `SELECT coalesce(phase,'') FROM gov_agents a LEFT JOIN sandbox_holds h ON a.id=h.agent WHERE a.id=$1`, agent).Scan(&phase); err != nil {
		return nil, Conflict
	}
	if action == "archive" && phase != "pending" && phase != "failed" || action == "destroy" && phase != "" && phase != "restored" {
		return nil, Conflict
	}
	e, code := sandbox.EnvironmentOf(ctx, s.Socket, agent)
	if code != 200 && !(code == 404 && action == "archive") {
		return nil, Conflict
	}
	var err error
	if e.Running {
		if action == "destroy" {
			return nil, Conflict
		}
		if err = s.docker(ctx, "stop", e.ID).Run(); err != nil {
			return nil, err
		}
	}
	var receipts []Receipt
	if action == "archive" || s.Before["destroy"] {
		kind := "manual"
		if action == "archive" {
			kind = "archive"
		}
		receipts, err = s.backup(ctx, kind, agent)
		if err != nil {
			return nil, err
		}
	}
	id, code := sandbox.OwnedID(ctx, s.Socket, agent)
	if code != 200 && code != 404 || id != e.ID {
		return nil, Conflict
	}
	if id != "" {
		if err = s.docker(ctx, "rm", "-v", id).Run(); err != nil {
			return nil, err
		}
	}
	if phase != "" {
		_, err = s.DB.Exec(ctx, "UPDATE sandbox_holds SET phase='archived' WHERE agent=$1 AND phase=$2", agent, phase)
	}
	return receipts, err
}

func (s *Service) restoreAgent(ctx context.Context, q Request) error {
	if _, code := sandbox.OwnedID(ctx, s.Socket, q.Agent); code != 404 {
		return Conflict
	}
	dir, err := os.MkdirTemp("", "za-restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err = s.Targets[q.Target].restore(ctx, q.Snapshot, dir); err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return err
	}
	var m manifest
	if json.Unmarshal(raw, &m) != nil || m.Agents[q.Agent].ID == "" {
		return Invalid
	}
	if s.Before["restore"] {
		if _, err = s.backup(ctx, "manual", ""); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var phase string
		if err := tx.QueryRow(ctx, `SELECT phase FROM sandbox_holds h JOIN gov_agents a ON a.id=h.agent WHERE h.agent=$1 AND NOT enabled FOR UPDATE`, q.Agent).Scan(&phase); err != nil || phase != "archived" && phase != "restored" {
			return Conflict
		}
		e := m.Agents[q.Agent]
		id, err := sandbox.Recreate(ctx, s.Socket, s.Image, q.Agent, e)
		if err != nil {
			return err
		}
		// A retained quota volume may still contain a newer workspace. Never merge
		// the two generations or replace any current files.
		if err = s.populate(ctx, id, filepath.Join(dir, q.Agent+".tar")); err != nil {
			s.docker(context.WithoutCancel(ctx), "rm", "-v", id).Run()
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE sandbox_holds SET phase='restored' WHERE agent=$1", q.Agent)
		return err
	})
}

func (s *Service) Watch(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if _, err := s.Run(ctx, "tick", Request{}); err != nil && !errors.Is(err, Conflict) {
				log.Print("backup or verification failed; inspect recovery state")
			}
		}
	}
}
