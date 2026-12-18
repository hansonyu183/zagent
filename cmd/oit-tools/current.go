//go:build oit_wait

package main

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hansonyu183/zagent/internal/abgate"
	"github.com/hansonyu183/zagent/internal/management"
	"github.com/hansonyu183/zagent/internal/oit"
)

func init() { managementCurrent = serveCurrent }

type liveAA struct {
	id       string
	original aaOriginal
	evidence management.OperationEvidence
	timer    *time.Timer
}

func (h host) aaEvidence(ctx context.Context, a aaOriginal) (management.OperationEvidence, error) {
	var empty management.OperationEvidence
	q := a.Check
	h.agent = a.Agent
	var source any
	if q.Phase != "permission" || h.verifyAA(ctx, a.Ledger, a.Operator, a.Login, q, &source).State != "confirmation-required" {
		return empty, oit.ErrDenied
	}
	p := h.browserSession(a.Login)
	return h.aaDigest(p, q, source), nil
}

func (h host) aaDigest(p oit.BrowserSession, q oit.AACheck, source any) management.OperationEvidence {
	digest := func(label string, values ...any) [32]byte {
		mac := hmac.New(sha256.New, h.requests.digest[:])
		mac.Write([]byte("aa/v1/" + label + "\x00"))
		if json.NewEncoder(mac).Encode(values) != nil {
			return [32]byte{}
		}
		return [32]byte(mac.Sum(nil))
	}
	return management.OperationEvidence{Binding: p.Binding, Operation: "operation:oit:sup.v_ab." + q.Action,
		Target:     digest("target", q.Number, q.ID, q.SourceNumber, q.SourceID, q.SourceItemID),
		Parameters: digest("parameters", q), Baseline: digest("baseline", h.Version, p.Token, q.Baseline, source)}
}

type currentHost struct {
	host
	live sync.Map // only pending AA requests, bounded by online session expiry
}

func (s *currentHost) forget(key string) {
	if v, ok := s.live.LoadAndDelete(key); ok {
		v.(*liveAA).timer.Stop()
	}
}

func (s *currentHost) current(ctx context.Context, key string) (management.OperationEvidence, error) {
	var op management.OperationEvidence
	if strings.HasPrefix(key, "aa:") {
		v, ok := s.live.Load(key)
		if !ok {
			return op, oit.ErrDenied
		}
		a := v.(*liveAA)
		fresh, err := s.aaEvidence(ctx, a.original)
		if err != nil || fresh != a.evidence {
			return op, oit.ErrDenied
		}
		if latest, _ := s.live.Load(key); latest != a {
			return op, oit.ErrDenied
		}
		return fresh, nil
	}
	h := s.host
	r, err := h.restoreRequest(ctx, key, true)
	if err != nil {
		return op, err
	}
	err = h.confirm(ctx, r, func(h *host, ctx context.Context, key string, b oit.Binding, name string, fn abCurrent) error {
		var e error
		op, e = h.confirmations(b, name, fn).Current(ctx, key)
		return e
	}, nil)
	return op, err
}

func (s *currentHost) respond(ctx context.Context, c net.Conn) {
	defer c.Close()
	ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if c.SetDeadline(deadline) != nil {
		return
	}
	line, err := bufio.NewReader(io.LimitReader(c, 1024)).ReadBytes('\n')
	var key string
	if err != nil || json.Unmarshal(line, &key) != nil || key == "" {
		return
	}
	op, err := s.current(ctx, key)
	if err == nil {
		_ = json.NewEncoder(c).Encode(op)
	}
}

func serveCurrent(h *host, ctx context.Context) error {
	if _, err := h.db.Exec(ctx, `CREATE TABLE IF NOT EXISTS oit_aa_results(request_key text PRIMARY KEY,sealed bytea NOT NULL)`); err != nil {
		return err
	}
	l, err := abgate.Listen(os.Getenv("ZAGENT_CONFIRM_CURRENT_SOCKET"))
	if err != nil {
		return err
	}
	defer l.Close()
	s := currentHost{host: *h}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.respond(ctx, c)
		}
	}()
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var cmd struct {
			Mode, Key string
			Original  aaOriginal
		}
		if err := in.Decode(&cmd); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if cmd.Mode == "apply" || cmd.Mode == "verify" {
			var result reply
			if cmd.Mode == "apply" {
				result = s.apply(ctx, cmd.Key)
			} else {
				result = h.verifyResult(ctx, cmd.Key, cmd.Original)
			}
			if err = out.Encode(result); err != nil {
				return err
			}
			continue
		}
		if cmd.Mode == "forget" {
			s.forget(cmd.Key)
			if err = out.Encode(reply{State: "forgotten"}); err != nil {
				return err
			}
			continue
		}
		var receipt management.Confirmation
		key := cmd.Key
		initial := cmd.Mode == "begin" && key == ""
		if initial {
			var nonce [32]byte
			if _, err = rand.Read(nonce[:]); err != nil {
				return err
			}
			key = "aa:" + hex.EncodeToString(nonce[:])
			if err = out.Encode(reply{State: "execution", Result: key}); err != nil {
				return err
			}
			// Require the host to persist this independent key before registration.
			var saved string
			if in.Decode(&saved) != nil || saved != key {
				return oit.ErrDenied
			}
		} else if cmd.Mode != "resume" || !strings.HasPrefix(key, "aa:") {
			return oit.ErrDenied
		}
		var fresh management.OperationEvidence
		store := management.Confirmations{DB: h.db, Current: func(ctx context.Context, k string) (management.OperationEvidence, error) {
			if k != key {
				return management.OperationEvidence{}, oit.ErrDenied
			}
			op, e := h.aaEvidence(ctx, cmd.Original)
			fresh = op
			return op, e
		}}
		if initial {
			receipt, err = store.Wait(ctx, key)
		} else {
			s.forget(key)
			receipt, err = store.Reconcile(ctx, key)
		}
		response := reply{State: "unavailable"}
		if err == nil {
			if receipt.State == "waiting" || receipt.State == "approved" {
				a := &liveAA{id: receipt.ID, original: cmd.Original, evidence: fresh}
				s.live.Store(key, a)
				a.timer = time.AfterFunc(time.Until(cmd.Original.Login.Data.AbsoluteExpiresAt), func() { s.live.CompareAndDelete(key, a) })
			}
			response = reply{State: receipt.State, Result: receipt.ID}
		}
		if err = out.Encode(response); err != nil {
			return err
		}
	}
}

// Only the private host pipe supplies online originals. Never persist tokens
// or accept operations, principals or approval IDs on the manager socket.
type aaOriginal struct {
	Agent, Ledger, Operator string
	Login                   browserLogin
	Check                   oit.AACheck
}
