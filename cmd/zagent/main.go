package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hansonyu183/zagent/internal/abgate"
	"github.com/hansonyu183/zagent/internal/endpoint"
	"github.com/hansonyu183/zagent/internal/freehandhost/preferences"
	"github.com/hansonyu183/zagent/internal/management"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	password := os.Getenv("ZAGENT_PASSWORD")
	if password == "" {
		log.Fatal("set ZAGENT_PASSWORD")
	}
	db, err := pgxpool.New(context.Background(), "")
	if err != nil {
		log.Fatal("invalid PostgreSQL configuration")
	}
	defer db.Close()
	mux := http.NewServeMux()
	if management.Register(mux, db, password, preferences.Read, preferences.Search) != nil {
		log.Fatal("management database unavailable")
	}
	for _, name := range []string{"openapi.yaml", "sandbox.yaml", "governance.yaml"} {
		mux.HandleFunc("GET /"+name, func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "contracts/"+name) })
	}
	mux.Handle("GET /assets/", http.FileServer(http.Dir("web/dist")))
	for _, path := range []string{"GET /{$}", "GET /app/"} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "web/dist/index.html") })
	}

	server := http.Server{Addr: endpoint.Address(), Handler: mux, ReadTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	if err := serve(&server, db); err != nil {
		log.Fatal(err)
	}
}

func serve(server *http.Server, db *pgxpool.Pool) error {
	httpListener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return err
	}
	defer httpListener.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	services := map[string]func(context.Context, net.Listener, *pgxpool.Pool) error{
		"ZAGENT_DECISION_SOCKET": management.ServeDecisions,
		"ZAGENT_CONFIRM_SOCKET":  management.ServeReceipts,
		"ZAGENT_PRESENCE_SOCKET": management.ServePresence,
	}
	failed := make(chan error, len(services)+1)
	for name, run := range services {
		path := os.Getenv(name)
		if path == "" {
			continue
		}
		listener, err := abgate.Listen(path)
		if err != nil {
			return fmt.Errorf("%s unavailable: %w", name, err)
		}
		defer listener.Close()
		go func() { failed <- run(ctx, listener, db) }()
	}
	defer server.Close()
	go func() { failed <- server.Serve(httpListener) }()
	select {
	case <-ctx.Done():
		return nil
	case err := <-failed:
		return err
	}
}
