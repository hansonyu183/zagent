// oit-tools runs on the trusted host with one private stdio pipe per Agent.
// Only the host chooses the principal. Never run this binary in the sandbox.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

const operation = "sup.v_ab.by-number"

type host struct {
	agent   string
	db      *pgxpool.Pool
	service *oit.Service
}

type reply struct {
	State string        `json:"state"`
	Tools []string      `json:"tools,omitempty"`
	Rows  []oit.Receipt `json:"rows,omitempty"`
}

func (h host) policy(ctx context.Context) string {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "unavailable"
	}
	defer tx.Rollback(ctx)
	result, err := governance.CheckPolicy(ctx, tx, governance.Check{Agent: h.agent, Resource: "operation:oit:" + operation})
	if errors.Is(err, governance.Forbidden) {
		return "denied"
	}
	if err != nil {
		return "unavailable"
	}
	return result.(map[string]string)["decision"]
}

func (h host) handle(ctx context.Context, line []byte) reply {
	var q struct{ Action, Ledger, Module, Tool, Number string }
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&q) != nil || decoder.Decode(new(any)) != io.EOF || q.Ledger == "" || q.Module != "sup" {
		return reply{State: "invalid"}
	}
	catalog := q.Action == "catalog" && q.Tool == "" && q.Number == ""
	if !catalog && (q.Action != "call" || q.Tool != operation || q.Number == "") {
		return reply{State: "invalid"}
	}
	if state := h.policy(ctx); state != "allow" {
		return reply{State: state}
	}
	if catalog {
		if err := h.service.CheckReceiptAccess(ctx, h.agent, q.Ledger); err != nil {
			return failure(err)
		}
		return reply{State: "ok", Tools: []string{operation}}
	}
	rows, err := h.service.Receipts(ctx, oit.Request{Agent: h.agent, Ledgers: []string{q.Ledger}}, q.Number)
	if err != nil {
		return failure(err)
	}
	return reply{State: "ok", Rows: rows}
}

func failure(err error) reply {
	if errors.Is(err, oit.ErrDenied) {
		return reply{State: "denied"}
	}
	return reply{State: "unavailable"}
}

func main() {
	if len(os.Args) != 2 || os.Args[1] == "" {
		log.Fatal("host principal required")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		log.Fatal("invalid database configuration")
	}
	defer db.Close()
	key, err := hex.DecodeString(os.Getenv("ZAGENT_OIT_SEAL_KEY"))
	if err != nil {
		log.Fatal("invalid encryption key")
	}
	service, err := oit.NewToolService(ctx, db, os.Getenv("OIT_URL"), key, os.Getenv("OIT_AGENT_KEY"))
	if err != nil {
		log.Fatal("authorization unavailable")
	}
	h := host{os.Args[1], db, service}
	lines := bufio.NewScanner(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	for lines.Scan() {
		if out.Encode(h.handle(ctx, lines.Bytes())) != nil {
			return
		}
	}
	if lines.Err() != nil {
		log.Fatal("input failed")
	}
}
