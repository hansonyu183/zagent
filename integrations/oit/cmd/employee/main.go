package main

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"github.com/hansonyu183/zagent/integrations/oit/authority"
	"github.com/hansonyu183/zagent/integrations/oit/employeehost"
)

func main() {
	path := flag.String("employee-host", "", "trusted Freehand host settings (requires connected Unix socket on stdin)")
	addr := flag.String("oit", "", "loopback OIT host:port")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	client, err := authority.New(*addr)
	if err != nil || flag.NArg() != 0 {
		os.Exit(2)
	}
	if employeehost.Serve(ctx, client, *path) != nil {
		os.Exit(1)
	}
}
