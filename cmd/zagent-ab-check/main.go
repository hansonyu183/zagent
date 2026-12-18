// The credential-bearing tool process is separate from recovery and scheduling.
package main

import (
	"context"
	"encoding/hex"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/hansonyu183/zagent/internal/abgate"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		log.Fatal("invalid tool database configuration")
	}
	defer db.Close()
	key, err := hex.DecodeString(os.Getenv("ZAGENT_OIT_SEAL_KEY"))
	if err != nil || len(key) != 32 {
		log.Fatal("invalid tool key")
	}
	s, err := oit.NewToolService(ctx, db, os.Getenv("OIT_URL"), key, os.Getenv("OIT_DELEGATION_KEY"))
	if err != nil {
		log.Fatal("tool initialization failed")
	}
	l, err := abgate.Listen(os.Getenv("ZAGENT_AB_SOCKET"))
	if err != nil {
		log.Fatal("private AB socket unavailable")
	}
	defer l.Close()
	if abgate.Serve(ctx, l, db, s) != nil && ctx.Err() == nil {
		log.Fatal("tool socket failed")
	}
}
