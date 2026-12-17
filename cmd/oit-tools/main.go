// oit-tools runs on the trusted host. Tool calls use a private stdio pipe per Agent.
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
	"time"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5/pgxpool"
)

type host struct {
	release
	agent    string
	db       *pgxpool.Pool
	service  *oit.Service
	requests *executions
	handoff  *abHandoff
}

type reply struct {
	Result any           `json:"result,omitempty"`
	State  string        `json:"state"`
	Tools  []string      `json:"tools,omitempty"`
	Rows   []oit.Receipt `json:"rows,omitempty"`
}

func (h *host) policy(ctx context.Context) string {
	return h.policyFor(ctx, h.operation())
}

func (h *host) policyFor(ctx context.Context, operation string) string {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "unavailable"
	}
	defer tx.Rollback(ctx)
	result, err := governance.CheckPolicy(ctx, tx, governance.Check{Agent: h.agent, Resource: operation})
	if errors.Is(err, governance.Forbidden) {
		return "denied"
	}
	if err != nil {
		return "unavailable"
	}
	return result.(map[string]string)["decision"]
}

func (h *host) operation() string { return "operation:oit:" + h.Tool }

func (h *host) dispatch(ctx context.Context, line []byte, started *string) reply {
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
	if started != nil && h.handoff == nil && (catalog || state != "confirm") {
		return reply{State: "unavailable"}
	}
	if state == "confirm" && !catalog && (started != nil || managementWait != nil) {
		r, err := h.begin(ctx, q.Ledger, q.Number)
		if err != nil {
			return reply{State: "unavailable"}
		}
		if started != nil {
			*started = r.key
		}
		err = h.confirm(ctx, r, managementWait, nil)
		if err != nil {
			return reply{State: "unavailable"}
		}
	}
	if state != "allow" {
		return reply{State: state}
	}
	if catalog {
		return h.catalog(ctx, q.Ledger)
	}
	rows, err := h.service.Receipts(ctx, oit.Request{Agent: h.agent, Ledgers: []string{q.Ledger}}, q.Number)
	if err != nil {
		return failure(err)
	}
	return reply{State: "ok", Rows: rows}
}

func (h *host) catalog(ctx context.Context, ledger string) reply {
	if err := h.service.CheckReceiptAccess(ctx, h.agent, ledger); err != nil {
		return failure(err)
	}
	return reply{State: "ok", Tools: []string{h.Tool}}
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
	return h.sandboxClient(ctx, func(line []byte, send sendReply) error {
		if h.handoff == nil {
			return send(h.dispatch(ctx, line, nil))
		}
		call, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		var key string
		r := h.dispatch(call, line, &key)
		if key == "" {
			return send(r)
		}
		return h.handoff.finish(call, h, key, r.State == "confirm", send)
	})
}

type sendReply func(reply) error

func (h *host) sandboxClient(ctx context.Context, handle func([]byte, sendReply) error) error {
	socket := os.Getenv("ZAGENT_SOCKET")
	id, code := sandbox.OwnedID(ctx, socket, h.agent)
	if code != 200 || id == "" {
		return errors.New("sandbox unavailable")
	}
	return sandbox.ServeClientWithSend(ctx, socket, id, []string{"python", "-I", "/opt/tool.py", "serve"}, func(line []byte, write func(any) error) error {
		return handle(line, func(r reply) error {
			status := 503
			switch r.State {
			case "ok":
				status = 200
			case "invalid":
				status = 400
			case "denied":
				status = 403
			}
			return write(map[string]any{"code": status, "data": r})
		})
	})
}

var managementDeliver func(*host, context.Context, string, sendReply) error

func main() {
	agentOnline := flag.Bool("freehand-online", false, "private browser logins for a running sandbox: agent ledger operator")
	online := flag.Bool("online", false, "private browser sign-in then scoped reads: agent ledger operator module")
	payables := flag.Bool("payables", false, "online payable sign-in and verified filters on private stdin: agent ledger operator")
	login := flag.Bool("login-catalog", false, "read trusted browser sign-ins on private stdin: agent ledger module")
	reference := flag.Bool("ab-reference", false, "serve private AB source checks for trusted hosts")
	deliver := flag.Bool("deliver", false, "consume one approved AB read on private host stdout: agent request-key")
	begin := flag.Bool("begin", false, "start one confirmation on private host stdin and return its execution key")
	resume := flag.Bool("resume", false, "reconcile one trusted AB execution: agent request-key")
	handoff := flag.Bool("freehand-handoff", false, "Freehand with trusted AB host on inherited Unix socket FD 3")
	freehand := flag.Bool("freehand", false, "serve the Freehand client in this Agent's sandbox")
	inspect := flag.Bool("contracts", false, "verify the trusted release without credentials")
	flag.Parse()
	if flag.NFlag() > 1 {
		log.Fatal("choose one host mode")
	}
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
	byKey := *resume || *deliver
	if *online {
		if flag.NArg() != 4 || flag.Arg(0) == "" || flag.Arg(1) == "" || flag.Arg(2) == "" || (flag.Arg(3) != "sup" && flag.Arg(3) != "ebm") {
			log.Fatal("expected agent ledger operator and sup or ebm")
		}
	} else if *login || *payables || *agentOnline {
		if flag.NArg() != 3 || flag.Arg(0) == "" || flag.Arg(1) == "" || flag.Arg(2) == "" {
			log.Fatal("expected agent ledger and module or operator")
		}
	} else if *reference {
		if flag.NArg() != 0 {
			log.Fatal("unexpected reference arguments")
		}
	} else if flag.Arg(0) == "" || (byKey && (flag.NArg() != 2 || flag.Arg(1) == "")) || (!byKey && flag.NArg() != 1) {
		log.Fatal("invalid host arguments")
	}
	out := json.NewEncoder(os.Stdout)
	if *deliver && managementDeliver == nil {
		if err := out.Encode(reply{State: "unavailable"}); err != nil {
			log.Fatal("output failed")
		}
		return
	}
	var link *abHandoff
	if *handoff {
		if managementDeliver == nil {
			log.Fatal("missing confirmation adapter")
		}
		var err error
		link, err = inheritedHandoff()
		if err != nil {
			log.Fatal("invalid handoff socket")
		}
		defer link.conn.Close()
	}
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		log.Fatal("invalid database configuration")
	}
	defer db.Close()
	if *agentOnline || *online || *payables || (*login && flag.Arg(2) != "sup") {
		service, err := oit.New(ctx, db, os.Getenv("OIT_URL"), nil, nil)
		h := host{agent: flag.Arg(0), db: db, service: service}
		if err != nil {
			log.Fatal("online database unavailable")
		}
		in := json.NewDecoder(os.Stdin)
		if *agentOnline {
			err = h.freehandOnline(ctx, flag.Arg(1), flag.Arg(2), in, out)
		} else if *online {
			err = h.serveOnline(ctx, flag.Arg(1), flag.Arg(2), flag.Arg(3), in, out)
		} else if *login {
			err = h.loginCatalog(ctx, flag.Arg(1), flag.Arg(2), in, out)
		} else {
			err = h.servePayables(ctx, flag.Arg(1), flag.Arg(2), in, out)
		}
		if err != nil {
			log.Fatal("online tools unavailable")
		}
		return
	}
	key, err := hex.DecodeString(os.Getenv("ZAGENT_OIT_SEAL_KEY"))
	if err != nil {
		log.Fatal("invalid encryption key")
	}
	service, err := oit.NewToolService(ctx, db, os.Getenv("OIT_URL"), key, os.Getenv("OIT_AGENT_KEY"))
	if err != nil {
		log.Fatal("authorization unavailable")
	}
	h := host{agent: flag.Arg(0), db: db, service: service}
	if *login {
		if err := h.loginCatalog(ctx, flag.Arg(1), flag.Arg(2), json.NewDecoder(os.Stdin), out); err != nil {
			log.Fatal("login catalog failed")
		}
		return
	}
	if *reference {
		if h.serveReferences(ctx) != nil {
			log.Fatal("AB reference service unavailable")
		}
		return
	}
	if *begin || byKey || managementWait != nil {
		h.requests, err = newExecutions(ctx, db, key)
		if err != nil {
			log.Fatal("execution storage unavailable")
		}
	}
	if byKey {
		if *deliver {
			err = managementDeliver(&h, ctx, flag.Arg(1), func(r reply) error { return out.Encode(r) })
		} else {
			err = out.Encode(h.resume(ctx, flag.Arg(1)))
		}
		if err != nil {
			log.Fatal("output failed")
		}
		return
	}
	if *freehand || *handoff {
		h.handoff = link
		if h.freehand(ctx) != nil {
			log.Fatal("Freehand client failed")
		}
		return
	}
	lines := bufio.NewScanner(os.Stdin)
	for lines.Scan() {
		if *begin {
			var receipt struct {
				State string `json:"state"`
				Key   string `json:"key,omitempty"`
			}
			receipt.State = h.dispatch(ctx, lines.Bytes(), &receipt.Key).State
			if out.Encode(receipt) != nil {
				log.Fatal("output failed")
			}
			return
		}
		if out.Encode(h.dispatch(ctx, lines.Bytes(), nil)) != nil {
			return
		}
	}
	if lines.Err() != nil {
		log.Fatal("input failed")
	}
}
