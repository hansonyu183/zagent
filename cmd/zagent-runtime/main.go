// Run next to the Docker engine and management service.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/hansonyu183/zagent/internal/egress"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	network := flag.Bool("egress", false, "attach the proxy to active sandboxes with zagent-bridge installed")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	socket := os.Getenv("ZAGENT_SOCKET")
	db, err := pgxpool.New(ctx, "")
	if err != nil || socket == "" {
		log.Fatal("missing runtime configuration")
	}
	defer db.Close()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var running sync.Map
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if sandbox.Reconcile(ctx, db, socket) != nil {
				log.Print("sandbox reconciliation failed")
				continue
			}
			if !*network {
				continue
			}
			rows, err := db.Query(ctx, "SELECT agent FROM sandbox_schedule WHERE active")
			if err != nil {
				log.Print("runtime inventory unavailable")
				continue
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				log.Print("runtime inventory unavailable")
				continue
			}
			for _, agent := range ids {
				if _, loaded := running.LoadOrStore(agent, true); loaded {
					continue
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					defer running.Delete(agent)
					proxy := egress.Proxy{DB: db, Socket: socket, Agent: agent}
					if proxy.Serve(ctx) != nil && ctx.Err() == nil {
						log.Print("sandbox egress disconnected")
					}
				}()
			}
		}
	}
}
