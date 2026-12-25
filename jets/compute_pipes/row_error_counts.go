package compute_pipes

import (
	"context"
	"database/sql"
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
	// rejects is set when the node has a jetrules operator, whose rules may reject
	// records; rejected counts the records they rejected, which count as errors too
	rejects  atomic.Bool
	rejected atomic.Int64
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

// rejectsRecords says that the node has an operator whose rules may reject a record:
// its count of rejected records is then 0, not null, when they reject none.
func (ctx *BuilderContext) rejectsRecords() {
	if c := ctx.rowErrorCounts(); c != nil {
		c.rejects.Store(true)
	}
}

// countRejectedRecord counts one record a rule rejected.
func (ctx *BuilderContext) countRejectedRecord() {
	if c := ctx.rowErrorCounts(); c != nil {
		c.rejects.Store(true)
		c.rejected.Add(1)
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

// Rejected returns the number of records the node's rules rejected; ok is false
// when the node runs no rules.
func (c *RowErrorCounts) Rejected() (n int64, ok bool) {
	if c == nil || !c.rejects.Load() {
		return 0, false
	}
	return c.rejected.Load(), true
}

// RecordRowErrorCounts writes the node's count of errors, and of records its rules
// rejected, to its pipeline_execution_details row, key: 0 when there were none, and
// NULL for the records when the node runs no rules. It writes nothing when none of
// the node's operators reports errors.
func RecordRowErrorCounts(ctx context.Context, db spanExecer, key int, counts *RowErrorCounts) error {
	n, ok := counts.Errors()
	if !ok {
		return nil
	}
	var rejected sql.NullInt64
	rejected.Int64, rejected.Valid = counts.Rejected()
	_, err := db.Exec(ctx, `UPDATE jetsapi.pipeline_execution_details
		SET (errors_count, rejected_records_count) = ($1, $2) WHERE key = $3`, n, rejected, key)
	if err != nil {
		return fmt.Errorf("while recording the count of errors on pipeline_execution_details %d: %v", key, err)
	}
	return nil
}
