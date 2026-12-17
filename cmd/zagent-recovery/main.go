// Offline disaster recovery never needs a running management service.
package main

import (
	"context"
	"flag"
	"log"
	"os"

	"github.com/hansonyu183/zagent/internal/recovery"
)

func main() {
	target := flag.Int("target", 0, "repository index")
	id := flag.String("snapshot", "", "full restic snapshot ID")
	dir := flag.String("dir", "", "new absolute directory")
	db := flag.String("db", "", "new database name beginning za_restore_")
	current := flag.String("current", "", "quiescent current authority database for reconciliation")
	agent := flag.String("agent", "", "identity to reconcile")
	plan := flag.String("plan", "", "single plan to reconcile after identity verification")
	flag.Parse()
	if *current != "" {
		if recovery.Reconcile(context.Background(), *db, *current, *id, *agent, *plan) != nil {
			log.Fatal("reconciliation refused")
		}
		return
	}
	s, err := recovery.Load(os.Getenv("ZAGENT_BACKUP_CONFIG"), nil)
	if err != nil || s.Recover(context.Background(), *target, *id, *dir, *db) != nil {
		log.Fatal("recovery failed; keep destination offline")
	}
}
