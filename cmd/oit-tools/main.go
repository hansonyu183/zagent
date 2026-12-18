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
	"slices"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5/pgxpool"
)

type host struct {
	container string
	release
	agent    string
	db       *pgxpool.Pool
	service  *oit.Service
	requests *executions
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
	if started != nil && (catalog || state != "confirm") {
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
		if h.confirm(ctx, r, managementWait, nil) != nil {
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
	return h.sandboxClient(ctx, func(line []byte) reply { return h.dispatch(ctx, line, nil) })
}
func (h *host) sandboxClient(ctx context.Context, handle func([]byte) reply) error {
	socket := os.Getenv("ZAGENT_SOCKET")
	id, code := sandbox.OwnedID(ctx, socket, h.agent)
	h.container = id
	if code != 200 || id == "" {
		return errors.New("sandbox unavailable")
	}
	return sandbox.ServeClient(ctx, socket, id, []string{"python", "-I", "/opt/tool.py", "serve"}, func(line []byte) (any, error) {
		r := handle(line)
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

var managementCurrent func(*host, context.Context) error
var managementDeliver func(*host, context.Context, string, *json.Encoder) error

func main() {
	aaCheck := flag.Bool("aa-check", false, "private online AA permission/result verification only: agent ledger operator")
	monitor := flag.Bool("monitor-online", false, "private online check only: agent ledger operator plan recipient recipient-operator")
	planCheck := flag.Bool("payable-monitor", false, "private plan check: agent ledger operator plan recipient recipient-operator")
	agentOnline := flag.Bool("freehand-online", false, "private browser logins for a running sandbox: agent ledger operator")
	online := flag.Bool("online", false, "private browser sign-in then scoped reads: agent ledger operator module")
	payables := flag.Bool("payables", false, "online payable sign-in and verified filters on private stdin: agent ledger operator")
	login := flag.Bool("login-catalog", false, "read trusted browser sign-ins on private stdin: agent ledger module")
	current := flag.Bool("confirm-current", false, "private confirmation evidence socket and trusted AA input")
	reference := flag.Bool("ab-reference", false, "serve private AB source checks for trusted hosts")
	deliver := flag.Bool("deliver", false, "consume one approved AB read on private host stdout: agent request-key")
	begin := flag.Bool("begin", false, "start one confirmation on private host stdin and return its execution key")
	resume := flag.Bool("resume", false, "reconcile one trusted AB execution: agent request-key")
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
	if *planCheck || *monitor {
		if flag.NArg() != 6 || slices.Contains(flag.Args(), "") {
			log.Fatal("invalid monitor arguments")
		}
	} else if *online {
		if flag.NArg() != 4 || flag.Arg(0) == "" || flag.Arg(1) == "" || flag.Arg(2) == "" || (flag.Arg(3) != "sup" && flag.Arg(3) != "ebm") {
			log.Fatal("expected agent ledger operator and sup or ebm")
		}
	} else if *aaCheck || *login || *payables || *agentOnline {
		if flag.NArg() != 3 || flag.Arg(0) == "" || flag.Arg(1) == "" || flag.Arg(2) == "" {
			log.Fatal("expected agent ledger and module or operator")
		}
	} else if *reference || *current {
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
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		log.Fatal("invalid database configuration")
	}
	defer db.Close()
	if *aaCheck || *monitor || *agentOnline || *online || *payables || (*login && flag.Arg(2) != "sup") {
		service, err := oit.New(ctx, db, os.Getenv("OIT_URL"), nil, nil)
		h := host{agent: flag.Arg(0), db: db, service: service}
		if err != nil {
			log.Fatal("online database unavailable")
		}
		in := json.NewDecoder(os.Stdin)
		if *aaCheck {
			err = out.Encode(h.aaCheck(ctx, flag.Arg(1), flag.Arg(2), in))
		} else if *monitor {
			err = h.monitorOnline(ctx, flag.Args(), in, out)
		} else if *agentOnline {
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
	service, err := oit.NewToolService(ctx, db, os.Getenv("OIT_URL"), key, os.Getenv("OIT_DELEGATION_KEY"))
	if err != nil {
		log.Fatal("authorization unavailable")
	}
	h := host{agent: flag.Arg(0), db: db, service: service}
	if *planCheck {
		if err := out.Encode(h.monitorPlan(ctx, flag.Args(), json.NewDecoder(os.Stdin))); err != nil {
			log.Fatal("output failed")
		}
		return
	}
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
	if *current {
		if managementCurrent == nil || managementCurrent(&h, ctx) != nil {
			log.Fatal("current unavailable")
		}
		return
	}
	if byKey {
		if *deliver {
			err = managementDeliver(&h, ctx, flag.Arg(1), out)
		} else {
			err = out.Encode(h.resume(ctx, flag.Arg(1)))
		}
		if err != nil {
			log.Fatal("output failed")
		}
		return
	}
	if *freehand {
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
