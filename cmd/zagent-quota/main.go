// zagent-quota is the trusted gateway's admission process. No model traffic
// passes through the management API. FD 3 is private to the provider adapter.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5"
)

func main() {
	if err := run(context.Background()); err != nil {
		switch err {
		case governance.Exhausted, governance.Conflict, governance.Forbidden, governance.Invalid:
			fmt.Fprintln(os.Stderr, err)
		default:
			fmt.Fprintln(os.Stderr, "gateway unavailable")
		}
		os.Exit(1)
	}
}
func run(ctx context.Context) error {
	if len(os.Args) != 2 {
		return governance.Invalid
	}
	var adapter *os.File
	if os.Args[1] == "reserve" {
		adapter = os.NewFile(3, "adapter")
		if adapter == nil {
			return governance.Invalid
		}
		defer adapter.Close()
		if info, err := adapter.Stat(); err != nil || info.Mode()&(os.ModeSocket|os.ModeNamedPipe) == 0 {
			return governance.Invalid
		}
	}
	db, err := pgx.Connect(ctx, "")
	if err != nil {
		return err
	}
	defer db.Close(ctx)
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	dec := json.NewDecoder(os.Stdin)
	dec.DisallowUnknownFields()
	var g governance.Grant
	switch os.Args[1] {
	case "reserve":
		var r governance.Reservation
		if dec.Decode(&r) != nil || dec.Decode(new(any)) != io.EOF {
			return governance.Invalid
		}
		g, err = governance.Reserve(ctx, tx, r)
	case "settle":
		var r governance.Receipt
		if dec.Decode(&r) != nil || dec.Decode(new(any)) != io.EOF {
			return governance.Invalid
		}
		err = governance.Settle(ctx, tx, r)
	default:
		return governance.Invalid
	}
	if err != nil && !errors.Is(err, governance.Exhausted) {
		return err
	}
	if e := tx.Commit(ctx); e != nil {
		return e
	}
	if err != nil {
		return err
	}
	if g.ID != "" {
		if err = json.NewEncoder(os.Stdout).Encode(g); err != nil {
			return err
		}
		_, err = adapter.Write(g.Secret)
	}
	return err
}
