package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/hansonyu183/zagent/internal/oit"
)

// Only the private host pipe supplies online originals. Never persist tokens
// or accept operations, principals or approval IDs on the manager socket.
type aaOriginal struct {
	Agent, Ledger, Operator string
	Login                   browserLogin
	Check                   oit.AACheck
}

// One private handoff per original. Only the private login
// supplies the action and document. No credential travels over the tool API.
type purchaseOffer struct {
	conn  net.Conn
	path  string
	check oit.AACheck
	done  chan string
	state string
}

func purchasePipe() (*purchaseOffer, error) {
	path := os.Getenv("ZAGENT_PURCHASE_EXECUTION")
	if path == "" {
		return nil, nil
	}
	if !filepath.IsAbs(path) {
		return nil, oit.ErrDenied
	}
	f := os.NewFile(3, "oit-purchase")
	if f == nil {
		return nil, oit.ErrDenied
	}
	defer f.Close()
	c, err := net.FileConn(f)
	if err != nil {
		return nil, err
	}
	if _, ok := c.(*net.UnixConn); !ok {
		c.Close()
		return nil, oit.ErrDenied
	}
	return &purchaseOffer{conn: c, path: path}, nil
}

func (p *purchaseOffer) tool() string { return "sup.v_ab." + p.check.Action }

func (p *purchaseOffer) available(ctx context.Context, h *host, l trustedLogin) bool {
	d := l.Data
	version := h.Version
	return p.done == nil && p.check.Phase == "permission" && h.canReadPosting(ctx) &&
		h.verifyAA(ctx, d.Ledger.ID, d.Operator.ID, l.browserLogin, p.check, new(any)).State == "confirmation-required" && h.Version == version
}

func (p *purchaseOffer) call(ctx context.Context, h *host, l trustedLogin, q agentQuery) reply {
	if q.Supplier != nil || len(q.Arguments) != 0 {
		return reply{State: "invalid"}
	}
	if p.done == nil {
		if !p.available(ctx, h, l) {
			return reply{State: "denied"}
		}
		p.done = make(chan string, 1)
		p.state = "pending"
		go func() { p.done <- p.submit(h.agent, l.browserLogin) }()
	} else {
		if h.onlinePolicy(ctx, p.tool()) != "confirm" || !h.canReadPosting(ctx) ||
			h.onlinePolicy(ctx, "sup.v_ab.source") != "allow" || h.service.CheckBrowser(ctx, h.browserSession(l.browserLogin), true) != nil {
			return reply{State: "denied"}
		}
		select {
		case p.state = <-p.done:
		default:
		}
	}
	return reply{State: "ok", Result: p.state}
}

// Never wait for employee input on the sandbox RPC. A repeat call only
// reads status. Reserve the private slot before begin, sync before Wait.
func (p *purchaseOffer) submit(agent string, login browserLogin) string {
	defer p.conn.Close()
	f, err := os.OpenFile(p.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "unresolved"
	}
	defer f.Close()
	dir, err := os.Open(filepath.Dir(p.path))
	if err != nil {
		return "unresolved"
	}
	defer dir.Close()
	o := aaOriginal{agent, login.Data.Ledger.ID, login.Data.Operator.ID, login, p.check}
	in, out := json.NewDecoder(p.conn), json.NewEncoder(p.conn)
	var key, result struct{ State, Result string }
	if p.conn.SetDeadline(time.Now().Add(9*time.Minute)) != nil || out.Encode(o) != nil || in.Decode(&key) != nil || key.State != "execution" || key.Result == "" {
		return "unresolved"
	}
	if _, err = f.WriteString(key.Result); err != nil || f.Sync() != nil || dir.Sync() != nil || out.Encode(key.Result) != nil || in.Decode(&result) != nil {
		return "unresolved"
	}
	switch result.State {
	case "rejected", "snapshot-matched":
		return result.State
	}
	return "unresolved"
}
