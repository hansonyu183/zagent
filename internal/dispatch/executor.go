//go:build collaboration && transfer

package dispatch

// The transfer scheduler retains the source key on the original batch.
// Read the executor of the locked attempt, even if ownership changed again.
const executorField = "s.executor"
const executorJoin = " JOIN scheduler_batches s ON s.id=b.id"
