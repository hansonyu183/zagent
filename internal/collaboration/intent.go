package collaboration

import (
	"context"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5"
)

// Intent is a host-side comparison, not a wire format. The trusted host pins
// the online employee and the exact Review shown for this request. A separate
// verifier must derive the same choice from collaboration-only evidence.
// The host supplies the trusted public key to ApplySignedIntent.
type Intent struct {
	Employee          oit.Identity
	RequestID, Action string
	Shown             Request
}

// ApplyIntent receives a host-owned local verifier, never a caller assertion.
// A revocation needs its own evidence, even after a verified approval.
func ApplyIntent(ctx context.Context, tx pgx.Tx, expected Intent, verify func() (Intent, error)) error {
	if verify == nil {
		return governance.Forbidden
	}
	actual, err := verify()
	if err != nil || actual != expected {
		return governance.Forbidden
	}

	// Keep task ownership stable before touching the request, matching
	// withdrawal and transfer lock order. Only the transition writes the row.
	// Decide/Revoke still enforce the current binding and handler at transition.
	current, err := read(tx.QueryRow(ctx, `SELECT r.task_id::text,r.requester,r.department,r.responder,r.scope
 FROM collaboration_requests r JOIN collaboration_tasks t ON t.id=r.task_id AND t.owner=r.responder
 WHERE r.id=$1 FOR SHARE OF t`, actual.RequestID))
	if err != nil {
		return err
	}
	if current != actual.Shown {
		return governance.Forbidden
	}
	if actual.Action == "revoked" {
		return Revoke(ctx, tx, actual.RequestID, actual.Employee)
	}
	return Decide(ctx, tx, actual.RequestID, actual.Employee, actual.Action)
}
