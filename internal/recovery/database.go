package recovery

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Capture schema and durable data only. New tables require explicit review
// before their contents enter a recovery set.
func (s *Service) dump(ctx context.Context, dir string) error {
	rows, err := s.DB.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname='public'
 AND tablename NOT IN ('gov_agents','gov_usage','gov_limits','gov_alerts','management_operations',
 'sandbox_events','sandbox_schedule','scheduler_agents','scheduler_plans','scheduler_batches','scheduler_host',
 'tool_library','tool_history','recovery_log')`)
	if err != nil {
		return err
	}
	skip, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	args := []string{"--format=custom", "--no-owner", "--no-acl", "--schema=public", "--file", filepath.Join(dir, "platform.dump")}
	for _, table := range skip {
		args = append(args, "--exclude-table-data=public."+pgx.Identifier{table}.Sanitize())
	}
	return exec.CommandContext(ctx, "pg_dump", args...).Run()
}

// Recover is an offline maintenance operation. Neither source database nor
// existing destination paths are accepted as restore targets.
func (s *Service) Recover(ctx context.Context, target int, id, dir, db string) error {
	if target < 0 || target >= len(s.Targets) || !regexp.MustCompile(`^za_restore_[a-z0-9_]{1,40}$`).MatchString(db) || !filepath.IsAbs(dir) {
		return Invalid
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err := s.Targets[target].restore(ctx, id, dir); err != nil {
		return err
	}
	file := filepath.Join(dir, "platform.dump")
	if _, err := os.Stat(file); err != nil {
		return err
	}
	if err := exec.CommandContext(ctx, "createdb", "-T", "template0", db).Run(); err != nil {
		return err
	}
	// Use one transaction for import and quarantine. No process can observe
	// the historical rows before they have been made inert.
	sql := filepath.Join(dir, "import.sql")
	if err := exec.CommandContext(ctx, "pg_restore", "--no-owner", "--no-acl", "-f", sql, file).Run(); err != nil {
		return err
	}
	defer os.Remove(sql)
	cmd := exec.CommandContext(ctx, "psql", "-X", "-v", "ON_ERROR_STOP=1", "-1", "-d", db, "-c", "DROP SCHEMA public", "-f", sql, "-f", "-")
	cmd.Stdin = strings.NewReader(`
 SET search_path=public;
 UPDATE gov_agents SET enabled=false,ledger=NULL,operator=NULL,owner_id=NULL,department='';
 UPDATE sandbox_schedule SET active=false,resident=false;
 UPDATE scheduler_plans SET cancelled=true,next_at=NULL;
 UPDATE scheduler_batches SET state='cancelled',expires=NULL WHERE state NOT IN ('done','denied','failed','cancelled');
 UPDATE tool_library SET installs='{}';
 DELETE FROM sandbox_holds;
 INSERT INTO sandbox_holds(agent,phase) SELECT id,'restored' FROM gov_agents;
 `)
	return cmd.Run()
}
