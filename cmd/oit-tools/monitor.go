package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"slices"
	"time"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/organization"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
)

const billsTool = "ebm.pay.DX.bills"

type monitorInput struct {
	Batch              scheduler.Batch
	Day                string
	Monitor, Recipient browserLogin
}

// The trusted host supplies both online sign-ins and the ledger business day.
// No scheduler payload, sandbox or model can invoke this private stream.
func (h *host) monitorOnline(ctx context.Context, args []string, in *json.Decoder, out *json.Encoder) error {
	if _, err := h.db.Exec(ctx, organization.Schema); err != nil {
		return err
	}
	for {
		var q monitorInput
		if err := in.Decode(&q); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if err := out.Encode(h.prepare(ctx, args, q)); err != nil {
			return err
		}
	}
}

func (h *host) prepare(ctx context.Context, args []string, q monitorInput) reply {
	if h.sync(ctx) != nil {
		return reply{State: "unavailable"}
	}
	if q.Batch.Plan != args[3] {
		return reply{State: "denied"}
	}
	for _, login := range []browserLogin{q.Monitor, q.Recipient} {
		if login.Code == nil || *login.Code != 0 || login.Model != h.Model || login.Data.Ledger.ID != args[1] || !slices.Contains(h.candidates("ebm", login).Tools, billsTool) {
			return reply{State: "denied"}
		}
	}
	m, r := h.browserSession(q.Monitor), h.browserSession(q.Recipient)
	r.Agent = args[4]
	if m.Operator != args[2] || r.Operator != args[5] {
		return reply{State: "denied"}
	}
	return h.assess(ctx, m.Binding, r.Binding, q.Batch, false, func() (bool, error) { return h.service.OnlineOverdue(ctx, m, r, q.Day) })
}

// One invocation per trusted claim. The pair and ledger timezone are supplied by the host, never
// selected by the schedule, model or an operator's login.
func (h *host) monitorPlan(ctx context.Context, args []string, in *json.Decoder) reply {
	var batch scheduler.Batch
	in.DisallowUnknownFields()
	if in.Decode(&batch) != nil || in.Decode(new(any)) != io.EOF || batch.Plan != args[3] {
		return reply{State: "invalid"}
	}
	if h.sync(ctx) != nil {
		return reply{State: "unavailable"}
	}
	if _, err := h.db.Exec(ctx, organization.Schema); err != nil {
		return reply{State: "unavailable"}
	}
	m := oit.Binding{Agent: h.agent, Identity: oit.Identity{Ledger: args[1], Operator: args[2]}}
	r := oit.Binding{Agent: args[4], Identity: oit.Identity{Ledger: args[1], Operator: args[5]}}
	return h.assess(ctx, m, r, batch, true, func() (bool, error) {
		name := os.Getenv("ZAGENT_LEDGER_TIMEZONE")
		zone, err := time.LoadLocation(name)
		if name == "" || err != nil {
			return false, oit.ErrUnavailable
		}
		return h.service.PayableMatch(ctx, m, r, time.Now().In(zone).Format("20060102"))
	})
}

func (h *host) assess(ctx context.Context, m, r oit.Binding, batch scheduler.Batch, delegated bool, match func() (bool, error)) reply {
	check := func() error {
		return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
			return organization.CheckReminder(ctx, tx, m, r, batch, "operation:oit:"+billsTool, delegated)
		})
	}
	if err := check(); err != nil {
		return failure(err)
	}
	due, err := match()
	if err != nil {
		return failure(err)
	}
	if err = check(); err != nil {
		return failure(err)
	}
	// Retire the lease even on no match. Never persist a business result or
	// mark offline execution/delivery successful. #47 rejects stale attempts.
	raw, err := json.Marshal(scheduler.Request{Action: "wait", ID: batch.ID, Attempt: batch.Attempt, Progress: "awaiting authorization"})
	if err != nil || (scheduler.Queue{DB: h.db}).Handle(ctx, h.agent, false, raw).Code != 200 {
		return reply{State: "unavailable"}
	}
	if due {
		return reply{State: "pending"}
	}
	return reply{State: "no-match"}
}
