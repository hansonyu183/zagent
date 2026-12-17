//go:build collaboration && transfer

package dispatch

// The transfer scheduler retains the source key on the original batch.
// Read the executor of the locked attempt, even if ownership changed again.
const executorField = "s.executor"
const executorJoin = " JOIN scheduler_batches s ON s.id=b.id"

// Only ResumeTransfer binds the accepted handover to a batch. A subsequent
// handover invalidates that binding even if the owner eventually returns.
const reportSender = `((c.transfer_id IS NULL AND src.executor IS NULL AND src.execution_transfer IS NULL)
 OR (src.execution_transfer=c.transfer_id AND src.executor=c.owner))`
