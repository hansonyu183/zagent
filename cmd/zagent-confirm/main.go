// The trusted employee adapter sends only the ID and proof on private stdin.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/hansonyu183/zagent/internal/endpoint"
)

func main() {
	if len(os.Args) != 1 || endpoint.SubmitDecision(context.Background(), os.Stdin) != nil {
		os.Exit(1)
	}
	fmt.Println("recorded")
}
