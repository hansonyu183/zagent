// The trusted channel adapter runs this once per signed operation. No
// management password, employee token or message is part of this interface.
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/hansonyu183/zagent/internal/endpoint"
)

func main() {
	if len(os.Args) != 2 {
		os.Exit(2)
	}
	proof, err := io.ReadAll(io.LimitReader(os.Stdin, endpoint.ProofLimit+1))
	if err != nil {
		os.Exit(1)
	}
	state, err := endpoint.Manage(context.Background(), os.Args[1], string(proof))
	if err != nil {
		os.Exit(1)
	}
	fmt.Println(state)
	if state == endpoint.Denied {
		os.Exit(3)
	}
}
