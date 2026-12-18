// Package taskclient reconciles a personal scheduled receipt against its native inbox.
// Never expose this client or its private return inbox to a sandbox.
package taskclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const operation = "sup.v_ab.by-number"
const Resource = "operation:oit:" + operation

type Client struct {
	Queue scheduler.Queue
	// Trusted host configuration, never derived from the task text.
	Owner        oit.Identity
	Plan, Number string
	// Returns is a private freehand.Schema database reserved for task returns.
	Returns *pgxpool.Pool
	// Tool constructs the trusted oit-tools command for the host-selected agent.
	Tool func(context.Context, string) *exec.Cmd
}

// Check the original personal batch and live policy before a read or return.
func (c Client) checkpoint(ctx context.Context, agent string, batch int64, attempt int) (state, ref string, err error) {
	err = pgx.BeginFunc(ctx, c.Queue.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT b.state,b.operation_ref FROM scheduler_batches b JOIN scheduler_plans p USING(agent,plan)
 WHERE b.agent=$1 AND b.id=$2 AND b.attempt=$3 AND b.plan=$4 AND p.resource=$5
 AND NOT p.cancelled AND p.trigger_kind='time' AND b.state IN ('running','checking') AND b.expires>clock_timestamp()`,
			agent, batch, attempt, c.Plan, Resource).Scan(&state, &ref); err != nil {
			return err
		}
		if err := scheduler.Allowed(ctx, tx, agent, scheduler.Permission); err != nil {
			return err
		}
		return scheduler.Allowed(ctx, tx, agent, Resource)
	})
	return
}

// Run takes only the trusted claim coordinates. Only the winner of submit
// may start work. Existing checkpoints (including checking) are read-only.
// Return opaque evidence to the scheduler, never a voucher or model output.
func (c Client) Run(ctx context.Context, agent string, batch int64, attempt int) (string, error) {
	state, prior, err := c.checkpoint(ctx, agent, batch, attempt)
	if err != nil {
		return "", err
	}
	owner := c.Owner
	ref := fmt.Sprintf("ab:%s:%d", agent, batch)
	currentBatch := func(ctx context.Context) error {
		phase, key, err := c.checkpoint(ctx, agent, batch, attempt)
		if err != nil || phase != state || key != ref {
			return freehand.ErrUnknown
		}
		return nil
	}
	self := func(ctx context.Context) (freehand.Scope, error) {
		s, err := freehandhost.ResolveSelf(ctx, c.Queue.DB, owner)
		if err != nil {
			return s, err
		}
		if s.Agent != agent {
			return freehand.Scope{}, oit.ErrDenied
		}
		return s, nil
	}
	check := func(ctx context.Context, s freehand.Scope, number string) error {
		if number != c.Number {
			return oit.ErrDenied
		}
		return oit.CheckABReference(ctx, oit.Binding{Agent: s.Agent, Identity: owner}, s.Ledger, number)
	}
	if prior == "" && state == "running" {
		if _, err = self(ctx); err != nil {
			return "", err
		}
		raw, _ := json.Marshal(scheduler.Request{Action: "submit", ID: batch, Attempt: attempt, Reference: ref})
		if c.Queue.Handle(ctx, agent, false, raw).Code != 200 {
			return "", freehand.ErrUnknown
		}
		current := func(ctx context.Context, _, _, _ string) (freehand.Scope, error) {
			return self(ctx)
		}
		// The source check may block on OIT. Fence the return after it.
		authorize := func(ctx context.Context, s freehand.Scope, number string) error {
			if err := check(ctx, s, number); err != nil {
				return err
			}
			return currentBatch(ctx)
		}
		if _, err = self(ctx); err != nil {
			return "", err
		}
		if err = currentBatch(ctx); err != nil {
			return "", err
		}
		text, err := c.read(ctx, agent, owner, c.Number)
		if err != nil {
			return "", err
		}
		box := freehand.Inbox{DB: c.Returns, Current: current, CheckAB: authorize, Command: freehandhost.Command(c.Queue.DB)}
		err = box.Deliver(ctx, freehand.Message{Entry: "business", MessageID: ref, ConversationID: ref, Text: text,
			Context: freehand.References{Document: &freehand.Document{Ledger: owner.Ledger, Type: "AB", Number: c.Number}}})
		if err != nil {
			return "", err
		}
	} else if prior != ref {
		return "", freehand.ErrUnknown
	}

	// Reconcile the native terminal receipt, not an acknowledgement invented
	// by the model. Missing/pending/cancelled cannot prove absence.
	err = c.Returns.QueryRow(ctx, `SELECT 1 FROM freehand_messages WHERE message_id=$1 AND conversation=$1
 AND ledger=$2 AND operator_id=$3 AND agent=$4 AND ab_number=$5 AND turn=1
 AND native_session IS NOT NULL AND reply IS NOT NULL`, ref, owner.Ledger, owner.Operator, agent, c.Number).Scan(nil)
	if err != nil {
		return "", freehand.ErrUnknown
	}
	s, err := self(ctx)
	if err != nil {
		return "", err
	}
	if err = check(ctx, s, c.Number); err != nil {
		return "", err
	}
	if err = currentBatch(ctx); err != nil {
		return "", err
	}
	return ref, nil
}

func (c Client) read(ctx context.Context, agent string, owner oit.Identity, number string) (string, error) {
	input, _ := json.Marshal(map[string]string{"action": "call", "module": "sup", "tool": operation, "ledger": owner.Ledger, "number": number})
	cmd := c.Tool(ctx, agent)
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if err != nil {
		return "", freehand.ErrUnknown
	}
	var result struct {
		State string
		Rows  []oit.Receipt
	}
	if json.Unmarshal(output, &result) != nil {
		return "", freehand.ErrUnknown
	}
	if result.State == "denied" {
		return "", oit.ErrDenied
	}
	if result.State != "ok" || len(result.Rows) != 1 {
		return "", freehand.ErrUnknown
	}
	row := result.Rows[0]
	if row.Source != owner || row.Number != number || row.NativeAmount == "" {
		return "", oit.ErrDenied
	}
	data, _ := json.Marshal(map[string]string{"nativeAmount": row.NativeAmount})
	return "收货查询结果，仅确认接收。" + string(data), nil
}
