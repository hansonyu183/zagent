// zagent-preferences is a private, read-only host process. It never installs
// the Inbox schema or starts a runtime.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/hansonyu183/zagent/internal/abgate"
	"github.com/hansonyu183/zagent/internal/freehandhost/preferences"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	history := flag.Bool("history", false, "serve only history locators on the dedicated history socket")
	flag.Parse()
	socket, key := preferences.Socket, "ZAGENT_PREFERENCES_DSN"
	if *history {
		socket, key = preferences.HistorySocket, "ZAGENT_HISTORY_DSN"
	}
	dsn := os.Getenv(key)
	if dsn == "" {
		log.Fatal("missing private reader DSN")
	}
	platform, err := pgxpool.New(ctx, "")
	if err != nil {
		log.Fatal("invalid platform configuration")
	}
	defer platform.Close()
	private, err := pgxpool.New(ctx, dsn)
	if err != nil {
		log.Fatal("invalid private configuration")
	}
	defer private.Close()
	listener, err := abgate.Listen(os.Getenv(socket))
	if err != nil {
		log.Fatal("private reader socket unavailable")
	}
	defer listener.Close()
	host := preferences.Host{Platform: platform, Private: private, History: *history}
	if err = host.Serve(ctx, listener); err != nil && ctx.Err() == nil {
		log.Fatal("private reader listener failed")
	}
}
