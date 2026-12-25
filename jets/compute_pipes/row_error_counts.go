package compute_pipes

import (
	"context"
	"fmt"
	"sync/atomic"
)

// RowErrorCounts counts the errors a node's operators met on their records,
// whether a process_errors row was written for them or not: an operator stops
// writing rows at its max_error_count and goes on counting. It is shared by the
// node's operators and their pool workers, and is safe for concurrent use. An
// error is counted as it is met, so the errors of a worker that then fails count.
type RowErrorCounts struct {
	// reports is set when the node has an operator that reports errors
	reports atomic.Bool
	errors  atomic.Int64
}

// reportsRowErrors says that the node has an operator that reports the errors it
// meets: its count is then 0, not null, when it meets none. An operator calls it
// when it is built.
func (ctx *BuilderContext) reportsRowErrors() {
	if c := ctx.rowErrorCounts(); c != nil {
		c.reports.Store(true)
	}
}

// countRowError counts one error an operator met.
func (ctx *BuilderContext) countRowError() {
	if c := ctx.rowErrorCounts(); c != nil {
		c.reports.Store(true)
		c.errors.Add(1)
	}
}

func (ctx *BuilderContext) rowErrorCounts() *RowErrorCounts {
	if ctx == nil || ctx.chResults == nil {
		return nil
	}
	return ctx.chResults.RowErrors
}

// Errors returns the number of errors met; ok is false when no operator of the
// node reports errors.
func (c *RowErrorCounts) Errors() (n int64, ok bool) {
	if c == nil || !c.reports.Load() {
		return 0, false
	}
	return c.errors.Load(), true
}

// RecordRowErrorCounts writes the node's count of errors to its
// pipeline_execution_details row, key: 0 when its operators met none, and
// nothing when none of them reports errors.
func RecordRowErrorCounts(ctx context.Context, db spanExecer, key int, counts *RowErrorCounts) error {
	n, ok := counts.Errors()
	if !ok {
		return nil
	}
	_, err := db.Exec(ctx, `UPDATE jetsapi.pipeline_execution_details SET errors_count = $1 WHERE key = $2`, n, key)
	if err != nil {
		return fmt.Errorf("while recording the count of errors on pipeline_execution_details %d: %v", key, err)
	}
	return nil
}
