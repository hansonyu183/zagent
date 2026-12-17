// Package taskclient connects trusted time claims to the existing task host.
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
	"github.com/hansonyu183/zagent/internal/organization"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/jackc/pgx/v5/pgxpool"
)

const operation = "sup.v_ab.by-number"
const Resource = "operation:oit:" + operation

type Client struct {
	Queue     scheduler.Queue
	Directory *organization.Directory
	Runs      *freehandhost.TaskRuns
	// Returns is a private freehand.Schema database reserved for task returns.
	Returns *pgxpool.Pool
	// Tool constructs the trusted oit-tools command for the host-selected agent.
	Tool func(context.Context, string) *exec.Cmd
}

// Run takes only the trusted claim coordinates. Only the winner of submit
// may start work. Existing checkpoints (including checking) are read-only.
// Return opaque evidence to the scheduler, never a voucher or model output.
func (c Client) Run(ctx context.Context, agent string, batch int64, attempt int) (string, error) {
	claim, err := c.Queue.TimeClaim(ctx, agent, batch, attempt)
	if err != nil {
		return "", err
	}
	if claim.Resource != Resource {
		return "", oit.ErrDenied
	}
	target := claim.Target
	owner := oit.Identity{Ledger: target.Ledger, Operator: target.Operator}
	key := freehandhost.TaskAttempt{Agent: agent, BatchID: batch, Attempt: attempt, TaskID: claim.TaskID}
	ref := fmt.Sprintf("ab:%s:%d", key.TaskID, batch)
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
		if number != target.Number {
			return oit.ErrDenied
		}
		return oit.CheckABReference(ctx, oit.Binding{Agent: s.Agent, Identity: owner}, s.Ledger, number)
	}
	if claim.Reference == "" && claim.State == "running" {
		if _, err = self(ctx); err != nil {
			return "", err
		}
		raw, _ := json.Marshal(scheduler.Request{Action: "submit", ID: batch, Attempt: attempt, Reference: ref})
		if c.Queue.Handle(ctx, agent, false, raw).Code != 200 {
			return "", freehand.ErrUnknown
		}
		reply, err := c.Directory.RunTask(ctx, c.Runs, key, "按号读取收货单。只返回工具名 "+operation)
		if err != nil {
			return "", err
		}
		if reply != operation {
			return "", oit.ErrDenied
		}
		current := func(ctx context.Context, _, _, _ string) (freehand.Scope, error) {
			return self(ctx)
		}
		// The source check may block on OIT. Fence the return after it.
		authorize := func(ctx context.Context, s freehand.Scope, number string) error {
			if err := check(ctx, s, number); err != nil {
				return err
			}
			return c.Directory.CheckAttempt(ctx, key)
		}
		if _, err = self(ctx); err != nil {
			return "", err
		}
		if err = c.Directory.CheckAttempt(ctx, key); err != nil {
			return "", err
		}
		text, err := c.read(ctx, agent, owner, target.Number)
		if err != nil {
			return "", err
		}
		box := freehand.Inbox{DB: c.Returns, Current: current, CheckAB: authorize, Command: freehandhost.Command(c.Queue.DB)}
		err = box.Deliver(ctx, freehand.Message{Entry: "business", MessageID: ref, ConversationID: ref, Text: text,
			Context: freehand.References{Document: &freehand.Document{Ledger: owner.Ledger, Type: "AB", Number: target.Number}}})
		if err != nil {
			return "", err
		}
	} else if claim.Reference != ref {
		return "", freehand.ErrUnknown
	}

	// Reconcile the native terminal receipt, not an acknowledgement invented
	// by the model. Missing/pending/cancelled cannot prove absence.
	err = c.Returns.QueryRow(ctx, `SELECT 1 FROM freehand_messages WHERE message_id=$1 AND conversation=$1
 AND ledger=$2 AND operator_id=$3 AND agent=$4 AND ab_number=$5 AND turn=1
 AND native_session IS NOT NULL AND reply IS NOT NULL`, ref, owner.Ledger, owner.Operator, agent, target.Number).Scan(nil)
	if err != nil {
		return "", freehand.ErrUnknown
	}
	s, err := self(ctx)
	if err != nil {
		return "", err
	}
	if err = check(ctx, s, target.Number); err != nil {
		return "", err
	}
	latest, err := c.Queue.TimeClaim(ctx, agent, batch, attempt)
	claim.Reference = ref
	if err != nil || latest != claim {
		return "", freehand.ErrUnknown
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
