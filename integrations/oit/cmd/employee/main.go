package main

import (
	"context"
	"flag"

	"github.com/hansonyu183/oit-go/cmd/oit/app"
	"github.com/hansonyu183/oit-go/cmd/oit/httpapi"
	"github.com/hansonyu183/zagent/integrations/oit/employeehost"
)

func main() {
	path := flag.String("employee-host", "", "trusted Freehand host settings (requires connected Unix socket on stdin)")
	app.Main(func(ctx context.Context, deps httpapi.Dependencies) error {
		return employeehost.Serve(ctx, deps, *path)
	})
}
