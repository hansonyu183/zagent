// zagent-scheduler runs on the trusted Docker host. Control mode is only
// for operators and authenticated platform adapters, never sandbox clients.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	control := flag.String("control", "", "trusted host JSON lines for a single Agent")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		log.Fatal("invalid database configuration")
	}
	defer db.Close()
	s := scheduler.Queue{DB: db}
	if *control != "" {
		lines := bufio.NewScanner(os.Stdin)
		out := json.NewEncoder(os.Stdout)
		for lines.Scan() {
			if out.Encode(s.Handle(ctx, *control, true, lines.Bytes())) != nil {
				return
			}
		}
		if lines.Err() != nil {
			log.Fatal("control input failed")
		}
		return
	}
	socket := os.Getenv("ZAGENT_SOCKET")
	if socket == "" || flag.NArg() == 0 {
		log.Fatal("provide socket and sandbox client command")
	}
	if _, err = db.Exec(ctx, scheduler.Schema); err != nil {
		log.Fatal("queue initialization failed")
	}
	s.Serve(ctx, socket, flag.Args())
}
