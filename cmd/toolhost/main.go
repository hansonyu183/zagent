// toolhost serves authenticated tool clients independently of the management API.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/hansonyu183/zagent/internal/toolkit"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	db, err := pgxpool.New(context.Background(), "")
	if err != nil {
		log.Fatal("invalid database configuration")
	}
	defer db.Close()
	l := toolkit.Library{DB: db, Runtime: toolkit.Runtime{Socket: os.Getenv("ZAGENT_SOCKET")}, DirectoryFile: os.Getenv("ZAGENT_TOOL_DIRECTORY")}
	if l.Runtime.Socket == "" || l.DirectoryFile == "" {
		log.Fatal("missing tool configuration")
	}
	port := os.Getenv("ZAGENT_TOOL_PORT")
	if port == "" {
		port = "8738"
	}
	server := http.Server{Addr: "127.0.0.1:" + port, Handler: l.AgentHandler(), ReadTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	log.Fatal(server.ListenAndServe())
}
