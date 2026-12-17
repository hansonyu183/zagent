package collaboration

import (
	"context"
	"crypto/ed25519"
	"strings"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5"
)

// ReplyHost belongs to the trusted adapter. Current must independently verify
// the sender, live channel binding and channel policy on every delivery.
// Never populate Current or Key from message fields.
type ReplyHost struct {
	Current func(context.Context) (oit.Identity, string, error)
	Key     ed25519.PublicKey
}

// A button must name its target. Free text must contain the entire request ID.
type Reply struct {
	RequestID, Button, Text string
}

type ReplyResult struct {
	State            string
	Applied, Clarify bool
}

func (r Reply) choice(id string) string {
	if r.Text == "" {
		if r.RequestID == id && (r.Button == "approved" || r.Button == "rejected") {
			return r.Button
		}
		return ""
	}
	if r.Button != "" || (r.RequestID != "" && r.RequestID != id) {
		return ""
	}
	text := strings.TrimSuffix(strings.TrimSpace(r.Text), "。")
	prefix, ok := strings.CutSuffix(text, id)
	if !ok {
		return ""
	}
	switch strings.TrimPrefix(strings.TrimSpace(prefix), "我") {
	case "批准请求", "批准协作请求", "同意请求", "同意协作请求":
		return "approved"
	case "拒绝请求", "拒绝协作请求":
		return "rejected"
	}
	return ""
}

// Respond takes the original host-pinned Review and employee. Only publish
// the result after commit. A reply cannot revoke or perform business work.
func (h ReplyHost) Respond(ctx context.Context, tx pgx.Tx, shown Intent, reply Reply, proof string) (ReplyResult, error) {
	if h.Current == nil {
		return ReplyResult{}, governance.Forbidden
	}
	who, channel, err := h.Current(ctx)
	if err != nil || who != shown.Employee {
		return ReplyResult{}, governance.Forbidden
	}
	switch channel {
	case "oit", "wechat-private", "wecom-private":
	default:
		return ReplyResult{}, governance.Forbidden
	}
	var result ReplyResult
	err = tx.QueryRow(ctx, `SELECT r.state`+handler+`
 AND r.task_id=$4 AND r.responder=$5 AND (r.decided_by IS NULL OR r.decided_by=b.agent)
 FOR SHARE OF p,b,o,t`, shown.RequestID, who.Ledger, who.Operator, shown.Shown.TaskID, shown.Shown.Responder).Scan(&result.State)
	if err != nil {
		return ReplyResult{}, deniedIfMissing(err)
	}
	if result.State != "pending" {
		return result, nil
	}
	shown.Action = reply.choice(shown.RequestID)
	if shown.Action == "" {
		result.Clarify = true
		return result, nil
	}
	if err = ApplySignedIntent(ctx, tx, shown, h.Key, proof); err != nil {
		return ReplyResult{}, err
	}
	return ReplyResult{State: shown.Action, Applied: true}, nil
}
