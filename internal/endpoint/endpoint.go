// Package endpoint defines the local management address shared by the host and CLI.
package endpoint

import (
	"log"
	"net"
	"os"
	"strconv"
)

func Address() string {
	port := os.Getenv("ZAGENT_PORT")
	if port == "" {
		port = "8737"
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		log.Fatal("invalid ZAGENT_PORT")
	}
	return net.JoinHostPort("127.0.0.1", port)
}
