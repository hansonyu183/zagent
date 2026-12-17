// Synthetic Agent in a scratch image. Only the AB request and reply cross stdio.
package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"time"
)

func main() {
	if len(os.Args) == 1 {
		time.Sleep(time.Hour)
		return
	}
	for _, env := range os.Environ() {
		if strings.HasPrefix(env, "PG") || strings.HasPrefix(env, "OIT_") || strings.HasPrefix(env, "ZAGENT_") {
			os.Exit(1)
		}
	}
	in := bufio.NewScanner(os.Stdin)
	const call = `{"action":"call","module":"sup","ledger":"west","tool":"sup.v_ab.by-number","number":"AB-1"}`
	const ok = `{"state":"ok","rows":[{"Source":{"Ledger":"west","Operator":"worker"},"Number":"AB-1","NativeAmount":"22.50"}]}`
	for i, want := range []string{ok, `{"state":"invalid"}`, ok, `{"state":"denied"}`, ok, `{"state":"unavailable"}`} {
		if i == 1 {
			fmt.Println(`{"action":"catalog","module":"sup","ledger":"west","agent":"other"}`)
		} else {
			fmt.Println(call)
		}
		if !in.Scan() || in.Text() != want {
			os.Exit(1)
		}
	}
}
