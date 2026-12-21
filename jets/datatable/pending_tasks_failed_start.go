package datatable

import (
	"context"
	"log"
)

// pendingToFailedSQL records a pending run failed when StartPendingTasks could not start its
// state machine, if it is still pending, as pendingToSubmittedSQL records a started run
// submitted. A start can fail after its execution has begun (StartExecution returning an
// error once the request reached the service), and that execution's status update may
// record the run first (claimStatus, status_update.go). Until 2026-12-20 the write was
// unconditional, so such a run was written back to failed with the start's error as its
// failure details, over the status and details its own update recorded.
const pendingToFailedSQL = `UPDATE jetsapi.pipeline_execution_status
	SET (status, failure_details, last_update) = ('failed', $1, DEFAULT)
	WHERE key = $2 AND status = 'pending'`

// recordFailedStart records the run of key failed with startErr as its failure details, if it
// is still pending (pendingToFailedSQL). A run recorded meanwhile keeps its status.
func (ctx *DataTableContext) recordFailedStart(key int64, startErr error) error {
	tag, err := ctx.Dbpool.Exec(context.Background(), pendingToFailedSQL, startErr.Error(), key)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		log.Printf("StartPendingTasks: the run with pipeline_execution_status key %d was recorded "+
			"while its state machine failed to start, it keeps its status", key)
	}
	return nil
}
