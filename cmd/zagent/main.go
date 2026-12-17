package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hansonyu183/zagent/internal/abgate"
	"github.com/hansonyu183/zagent/internal/endpoint"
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
	if management.Register(mux, db, password) != nil {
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
	if path := os.Getenv("ZAGENT_CONFIRM_SOCKET"); path != "" {
		httpListener, err := net.Listen("tcp", server.Addr)
		if err != nil {
			log.Fatal(err)
		}
		receipts, err := abgate.Listen(path)
		if err != nil {
			log.Fatal("private confirmation socket unavailable")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		defer receipts.Close()
		defer server.Close()
		failed := make(chan error, 2)
		go func() { failed <- management.ServeReceipts(ctx, receipts, db) }()
		go func() { failed <- server.Serve(httpListener) }()
		select {
		case <-ctx.Done():
		case err := <-failed:
			receipts.Close()
			log.Fatal(err)
		}
		return
	}
	log.Fatal(server.ListenAndServe())
}
