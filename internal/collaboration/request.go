// Package collaboration holds single-request approvals inside the trusted platform.
// Callers authenticate agents, verify employee intent and own the transaction.
// No transition dispatches work, grants tool access or confirms an operation.
package collaboration

import (
	"context"
	_ "embed"
	"errors"
	"strings"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5"
)

//go:embed schema.sql
var Schema string

// Scope contains review descriptions, never source records or returned data.
// The requester is the sole direct recipient. Origin is a host-provided description.
type Scope struct {
	Origin, Purpose, Work, Data, Operation, Expected string
}

type Request struct {
	TaskID, Requester, Department, Responder string
	Scope                                    Scope
}

func Ask(ctx context.Context, tx pgx.Tx, requester, responder, taskID string, s Scope) (string, error) {
	if requester == responder {
		return "", governance.Invalid
	}
	for _, field := range []string{s.Origin, s.Purpose, s.Work, s.Data, s.Operation, s.Expected} {
		if strings.TrimSpace(field) == "" {
			return "", governance.Invalid
		}
	}
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO collaboration_requests(task_id,transfer_id,requester,department,responder,scope)
 SELECT t.id,t.transfer_id,a.id,a.department,b.id,$4::jsonb FROM collaboration_participants a, collaboration_participants b
 JOIN collaboration_current_tasks t ON t.owner=b.id
 WHERE a.id=$1 AND b.id=$2 AND t.id=$3 FOR SHARE RETURNING id::text`, requester, responder, taskID, s).Scan(&id)
	return id, deniedIfMissing(err)
}

func deniedIfMissing(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return governance.Forbidden
	}
	return err
}

// A verified employee identity must still resolve to an active personal binding.
const employee = ` JOIN oit_bindings b ON b.ledger=$2 AND b.operator=$3 AND b.state='active'
 JOIN oit_agents o ON o.agent=b.agent AND o.kind='user' `

const requestColumns = `SELECT r.task_id::text,r.requester,r.department,r.responder,r.scope`

const linked = ` FROM collaboration_requests r
 JOIN collaboration_current_tasks t ON t.id=r.task_id AND t.owner=r.responder
 AND t.transfer_id IS NOT DISTINCT FROM r.transfer_id
 JOIN collaboration_participants p ON p.id=r.responder`

const pending = linked + employee + `
 WHERE r.id=$1 AND r.state='pending' AND p.responsible=b.agent`

func read(row pgx.Row) (Request, error) {
	var r Request
	if err := row.Scan(&r.TaskID, &r.Requester, &r.Department, &r.Responder, &r.Scope); err != nil {
		return Request{}, deniedIfMissing(err)
	}
	return r, nil
}

// Review is for the current approver only. Reassignment never changes the request.
func Review(ctx context.Context, tx pgx.Tx, id string, user oit.Identity) (Request, error) {
	return read(tx.QueryRow(ctx, requestColumns+pending+` FOR SHARE`, id, user.Ledger, user.Operator))
}

// Decide locks the live owner and binding through commit. Approval
// records intent only. It never clears a task hold or resumes a batch.
func Decide(ctx context.Context, tx pgx.Tx, id string, user oit.Identity, decision string) error {
	if decision != "approved" && decision != "rejected" {
		return governance.Invalid
	}
	return change(ctx, tx, `UPDATE collaboration_requests r SET state=$4,decided_at=now(),decided_by=p.responsible
 FROM (SELECT p.responsible`+pending+` FOR SHARE OF p,b,o,t) p
 WHERE r.id=$1 AND r.state='pending'`, id, user.Ledger, user.Operator, decision)
}

func Cancel(ctx context.Context, tx pgx.Tx, id, requester string) error {
	return change(ctx, tx, `UPDATE collaboration_requests SET state='cancelled',stopped_at=now()
 WHERE id=$1 AND state='pending' AND requester=$2`, id, requester)
}

const revocable = ` WHERE r.id=$1 AND r.state='approved' AND r.decided_by IN (
 SELECT p.id FROM collaboration_participants p` + employee + ` WHERE p.id=b.agent AND p.responsible=p.id FOR SHARE)`

// ReviewRevocation returns only the original display, never execution data.
// Being the responder's current manager alone does not authorize this read.
func ReviewRevocation(ctx context.Context, tx pgx.Tx, id string, user oit.Identity) (Request, error) {
	return read(tx.QueryRow(ctx, requestColumns+linked+revocable+` FOR SHARE`, id, user.Ledger, user.Operator))
}

func Revoke(ctx context.Context, tx pgx.Tx, id string, user oit.Identity) error {
	return change(ctx, tx, `UPDATE collaboration_requests r SET state='revoked',stopped_at=now()`+revocable, id, user.Ledger, user.Operator)
}

func change(ctx context.Context, tx pgx.Tx, sql string, args ...any) error {
	tag, err := tx.Exec(ctx, sql, args...)
	if err == nil && tag.RowsAffected() != 1 {
		return governance.Forbidden
	}
	return err
}

// Approved returns only the fixed scope to the original responder. Recheck
// before each step and release. This is neither a task claim nor a business grant.
func Approved(ctx context.Context, tx pgx.Tx, id, task, responder string) (Request, error) {
	return read(tx.QueryRow(ctx, requestColumns+linked+`
 JOIN collaboration_participants a ON a.id=r.requester
 WHERE r.id=$1 AND r.state='approved' AND r.task_id=$2 AND NOT t.paused AND r.responder=$3 FOR SHARE`, id, task, responder))
}
