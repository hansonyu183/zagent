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
	"flag"
	"io"
	"log"
	"os"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5/pgxpool"
)

type host struct {
	release
	agent   string
	db      *pgxpool.Pool
	service *oit.Service
}

type reply struct {
	State string        `json:"state"`
	Tools []string      `json:"tools,omitempty"`
	Rows  []oit.Receipt `json:"rows,omitempty"`
}

func (h *host) policy(ctx context.Context) string {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "unavailable"
	}
	defer tx.Rollback(ctx)
	result, err := governance.CheckPolicy(ctx, tx, governance.Check{Agent: h.agent, Resource: h.operation()})
	if errors.Is(err, governance.Forbidden) {
		return "denied"
	}
	if err != nil {
		return "unavailable"
	}
	return result.(map[string]string)["decision"]
}

func (h *host) operation() string { return "operation:oit:" + h.Tool }

func (h *host) handle(ctx context.Context, line []byte) reply {
	return h.dispatch(ctx, line, nil)
}

func (h *host) dispatch(ctx context.Context, line []byte, original *abRequest) reply {
	var q struct{ Action, Ledger, Module, Tool, Number string }
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&q) != nil || decoder.Decode(new(any)) != io.EOF || q.Ledger == "" {
		return reply{State: "invalid"}
	}
	if h.sync(ctx) != nil {
		return reply{State: "unavailable"}
	}
	if q.Module != h.Module {
		return reply{State: "invalid"}
	}
	catalog := q.Action == "catalog" && q.Tool == "" && q.Number == ""
	if !catalog && (q.Action != "call" || q.Tool != h.Tool || !h.validNumber(q.Number)) {
		return reply{State: "invalid"}
	}
	state := h.policy(ctx)
	if original != nil {
		// A pending operation can only register or reconcile. Never fall
		// through to a fresh read, even if the policy has since changed.
		if catalog || state != "confirm" || h.register(ctx, *original, q.Ledger, q.Number) != nil {
			return reply{State: "unavailable"}
		}
	}
	if state != "allow" {
		return reply{State: state}
	}
	if catalog {
		if err := h.service.CheckReceiptAccess(ctx, h.agent, q.Ledger); err != nil {
			return failure(err)
		}
		return reply{State: "ok", Tools: []string{h.Tool}}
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

// Freehand's tool client uses a code/data envelope and a private stdio pipe.
// Bind only the host-selected sandbox, never a command or identity from a request.
func (h *host) freehand(ctx context.Context) error {
	socket := os.Getenv("ZAGENT_SOCKET")
	id, code := sandbox.OwnedID(ctx, socket, h.agent)
	if code != 200 || id == "" {
		return errors.New("sandbox unavailable")
	}
	return sandbox.ServeClient(ctx, socket, id, []string{"python", "-I", "/opt/tool.py", "serve"}, func(line []byte) (any, error) {
		r := h.handle(ctx, line)
		status := 503
		switch r.State {
		case "ok":
			status = 200
		case "invalid":
			status = 400
		case "denied":
			status = 403
		}
		return map[string]any{"code": status, "data": r}, nil
	})
}

func main() {
	freehand := flag.Bool("freehand", false, "serve the Freehand client in this Agent's sandbox")
	inspect := flag.Bool("contracts", false, "verify the trusted release without credentials")
	flag.Parse()
	ctx := context.Background()
	if *inspect {
		var r release
		if r.sync(ctx) != nil {
			log.Fatal("invalid OIT release")
		}
		if json.NewEncoder(os.Stdout).Encode(r) != nil {
			log.Fatal("output failed")
		}
		return
	}
	if flag.NArg() != 1 || flag.Arg(0) == "" {
		log.Fatal("host principal required")
	}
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
	h := host{agent: flag.Arg(0), db: db, service: service}
	if *freehand {
		if h.freehand(ctx) != nil {
			log.Fatal("Freehand client failed")
		}
		return
	}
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
