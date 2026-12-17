// Emit only the pinned schema. The employee process never runs DDL.
package main

import (
	"fmt"
	"github.com/hansonyu183/zagent/adapters/freehand"
)

func main() { fmt.Print(freehand.Schema) }
