// zagent-bridge runs without credentials or policy inside the isolated namespace.
package main

import (
	"net"
	"os"

	"github.com/hansonyu183/zagent/internal/tunnel"
	"github.com/hashicorp/yamux"
)

func main() {
	listener, err := net.Listen("tcp", "127.0.0.1:3128")
	if err != nil {
		os.Exit(1)
	}
	defer listener.Close()
	session, err := yamux.Client(tunnel.Pipe{ReadCloser: os.Stdin, WriteCloser: os.Stdout}, nil)
	if err != nil {
		os.Exit(1)
	}
	defer session.Close()
	go func() { <-session.CloseChan(); listener.Close() }()
	for {
		local, err := listener.Accept()
		if err != nil {
			return
		}
		remote, err := session.Open()
		if err != nil {
			local.Close()
			return
		}
		go tunnel.Join(local, local, remote)
	}
}
