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
// The requester is the sole direct recipient. Task and Origin come from the host.
type Scope struct {
	Task, Origin, Purpose, Work, Data, Operation, Expected string
}

type Request struct {
	Requester, Department, Responder string
	Scope                            Scope
}

func Ask(ctx context.Context, tx pgx.Tx, requester, responder string, s Scope) (string, error) {
	if requester == responder {
		return "", governance.Invalid
	}
	for _, field := range []string{s.Task, s.Origin, s.Purpose, s.Work, s.Data, s.Operation, s.Expected} {
		if strings.TrimSpace(field) == "" {
			return "", governance.Invalid
		}
	}
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO collaboration_requests(requester,department,responder,scope)
 SELECT a.id,a.department,b.id,$3::jsonb FROM collaboration_participants a, collaboration_participants b
 WHERE a.id=$1 AND b.id=$2 FOR SHARE RETURNING id::text`, requester, responder, s).Scan(&id)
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

const pending = ` FROM collaboration_requests r JOIN collaboration_participants p ON p.id=r.responder` + employee + `
 WHERE r.id=$1 AND r.state='pending' AND p.responsible=b.agent`

func read(row pgx.Row) (Request, error) {
	var r Request
	if err := row.Scan(&r.Requester, &r.Department, &r.Responder, &r.Scope); err != nil {
		return Request{}, deniedIfMissing(err)
	}
	return r, nil
}

// Review is for the current approver only. Reassignment never changes the request.
func Review(ctx context.Context, tx pgx.Tx, id string, user oit.Identity) (Request, error) {
	return read(tx.QueryRow(ctx, `SELECT r.requester,r.department,r.responder,r.scope`+pending+` FOR SHARE`, id, user.Ledger, user.Operator))
}

// Decide locks the live owner and binding through commit. Only a successful
// transition to approved can enqueue work in this same transaction.
func Decide(ctx context.Context, tx pgx.Tx, id string, user oit.Identity, decision string) error {
	if decision != "approved" && decision != "rejected" {
		return governance.Invalid
	}
	return change(ctx, tx, `UPDATE collaboration_requests r SET state=$4,decided_at=now(),decided_by=p.responsible
 FROM (SELECT p.responsible`+pending+` FOR SHARE OF p,b,o) p
 WHERE r.id=$1 AND r.state='pending'`, id, user.Ledger, user.Operator, decision)
}

func Cancel(ctx context.Context, tx pgx.Tx, id, requester string) error {
	return change(ctx, tx, `UPDATE collaboration_requests SET state='cancelled',stopped_at=now()
 WHERE id=$1 AND state='pending' AND requester=$2`, id, requester)
}

func Revoke(ctx context.Context, tx pgx.Tx, id string, user oit.Identity) error {
	return change(ctx, tx, `UPDATE collaboration_requests SET state='revoked',stopped_at=now()
 WHERE id=$1 AND state='approved' AND decided_by IN (
 SELECT p.id FROM collaboration_participants p`+employee+` WHERE p.id=b.agent AND p.responsible=p.id FOR SHARE)`, id, user.Ledger, user.Operator)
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
	return read(tx.QueryRow(ctx, `SELECT r.requester,r.department,r.responder,r.scope
 FROM collaboration_requests r JOIN collaboration_participants p ON p.id=r.responder
 JOIN collaboration_participants a ON a.id=r.requester
 WHERE r.id=$1 AND r.state='approved' AND r.scope->>'Task'=$2 AND r.responder=$3 FOR SHARE`, id, task, responder))
}
