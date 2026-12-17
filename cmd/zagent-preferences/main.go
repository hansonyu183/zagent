// zagent-preferences is a private, read-only host process. It never installs
// the Inbox schema or starts a runtime.
package main

import (
	"context"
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
	dsn := os.Getenv("ZAGENT_PREFERENCES_DSN")
	if dsn == "" {
		log.Fatal("missing private preferences DSN")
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
	listener, err := abgate.Listen(os.Getenv(preferences.Socket))
	if err != nil {
		log.Fatal("private preferences socket unavailable")
	}
	defer listener.Close()
	host := preferences.Host{Platform: platform, Private: private}
	if err = host.Serve(ctx, listener); err != nil && ctx.Err() == nil {
		log.Fatal("preferences listener failed")
	}
}
