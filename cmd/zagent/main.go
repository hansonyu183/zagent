package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"time"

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
	mux.HandleFunc("GET /openapi.yaml", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "contracts/openapi.yaml") })
	mux.HandleFunc("GET /sandbox.yaml", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "contracts/sandbox.yaml") })
	mux.Handle("GET /assets/", http.FileServer(http.Dir("web/dist")))
	for _, path := range []string{"GET /{$}", "GET /app/"} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "web/dist/index.html") })
	}
	port := os.Getenv("ZAGENT_PORT")
	if port == "" {
		port = "8737"
	}
	server := http.Server{Addr: "127.0.0.1:" + port, Handler: mux, ReadTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	log.Fatal(server.ListenAndServe())
}
