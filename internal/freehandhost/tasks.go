package freehandhost

import (
	"context"
	"sync"

	"github.com/hansonyu183/zagent/adapters/freehand"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TaskAttempt is supplied by the trusted host from the registered task and
// claimed batch. It is not an authorization or a channel message.
type TaskAttempt struct {
	TaskID, Agent string
	BatchID       int64
	Attempt       int
}

// TaskRuns owns only in-flight turns in one host process. The scheduler
// still owns durable admission, retries and reconciliation.
type TaskRuns struct {
	active sync.Map // TaskAttempt -> context.CancelFunc
}

// Run requires a committed admission and submission checkpoint. Recheck
// authorization before disclosing any result, even if interruption raced it.
func (r *TaskRuns) Run(ctx context.Context, db *pgxpool.Pool, key TaskAttempt, message string) (string, error) {
	if key.TaskID == "" || key.Agent == "" || key.BatchID <= 0 || key.Attempt <= 0 {
		return "", freehand.ErrConflict
	}
	turn, cancel := context.WithCancel(ctx)
	defer cancel()
	if _, busy := r.active.LoadOrStore(key, cancel); busy {
		return "", freehand.ErrConflict
	}
	defer r.active.Delete(key)
	return freehand.RunTask(turn, Command(db)(turn, key.Agent), message)
}

// Interrupt consumes a trusted, already verified stop decision. A match
// means cancellation was requested. Only Run can confirm the native outcome.
func (r *TaskRuns) Interrupt(key TaskAttempt) bool {
	cancel, ok := r.active.Load(key)
	if ok {
		cancel.(context.CancelFunc)()
	}
	return ok
}
