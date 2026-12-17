package main

import (
	"context"
	"encoding/json"
	"io"
	"slices"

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
	check := func() error {
		return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
			return organization.CheckReminder(ctx, tx, m.Binding, r.Binding, q.Batch, "operation:oit:"+billsTool)
		})
	}
	if err := check(); err != nil {
		return failure(err)
	}
	due, err := h.service.OnlineOverdue(ctx, m, r, q.Day)
	if err != nil {
		return failure(err)
	}
	if err = check(); err != nil {
		return failure(err)
	}
	// Retire the lease even on no match. Never persist a business result or
	// mark offline execution/delivery successful. #47 rejects stale attempts.
	raw, err := json.Marshal(scheduler.Request{Action: "wait", ID: q.Batch.ID, Attempt: q.Batch.Attempt, Progress: "awaiting authorization"})
	if err != nil || (scheduler.Queue{DB: h.db}).Handle(ctx, h.agent, false, raw).Code != 200 {
		return reply{State: "unavailable"}
	}
	if due {
		return reply{State: "pending"}
	}
	return reply{State: "no-match"}
}
