//go:build !collaboration || !transfer

package dispatch

// Without ResumeTransfer only the source can execute a batch.
const executorField = "NULL::text"
const executorJoin = ""
