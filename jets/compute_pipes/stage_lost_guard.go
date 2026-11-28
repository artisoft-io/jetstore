package compute_pipes

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// A reducing step whose input stage has no partitions is skipped, and the run
// moves on to its next step (StartReducingComputePipes). That is right when the
// step before it wrote nothing: an empty input, a filter that kept no row. It is
// wrong when the step before it wrote rows and they did not reach the stage, for
// example an upload that left an empty object and reported success
// (GetComputePipesPartitions ignores empty objects): the run then completes with
// the rest of its steps unrun and nothing to say so.
//
// The writers' own record tells the two apart. Every partition writer records
// the rows it sent to each output channel, with the channel's destination, in
// jetsapi.pipeline_execution_channel_details (InsertChannelExecutionDetails), and
// a stage channel's destination ends in /process_name=<p>/session_id=<s>/step_id=<w>,
// the folder the reading step lists. So before skipping, the start sums the rows
// recorded to that folder, and refuses to skip a step whose stage was written to.

// stageRowsWrittenStmt sums the rows this session's partition writers recorded to
// one stage folder. The suffix is compared with right() rather than LIKE, so the
// underscores and dots of a step id are not wildcards; rtrim tolerates a
// trailing slash. A merge step records a NULL row count, which sum ignores.
const stageRowsWrittenStmt = `
	SELECT coalesce(sum(output_records_count), 0)
	FROM jetsapi.pipeline_execution_channel_details
	WHERE session_id = $1 AND output_type = $2
	  AND right(rtrim(output_location, '/'), length($3)) = $3`

// stageStepFolder is the folder, under the stage prefix, of one step id's
// partitions in a session. The partition writer writes there (write_step_id),
// GetComputePipesPartitions lists there (read_step_id), and the guard below
// matches the writers' recorded destination against it, so the three use this
// one function rather than three copies of the format.
func stageStepFolder(processName, sessionId, stepId string) string {
	return fmt.Sprintf("process_name=%s/session_id=%s/step_id=%s", processName, sessionId, stepId)
}

// stageFolderSuffix is the end of a stage channel's recorded destination for the
// write step id the reading step names: the writer records the folder above
// without its jets_partition segment (partitionPathPrefix).
func stageFolderSuffix(processName, sessionId, stepId string) string {
	return "/" + stageStepFolder(processName, sessionId, stepId)
}

// stageRowsWritten returns the rows this session's writers recorded to the stage
// folder of stepId.
func stageRowsWritten(ctx context.Context, dbpool *pgxpool.Pool, processName, sessionId, stepId string) (int64, error) {
	var rows int64
	err := dbpool.QueryRow(ctx, stageRowsWrittenStmt, sessionId, SinkJetsPartition,
		stageFolderSuffix(processName, sessionId, stepId)).Scan(&rows)
	return rows, err
}

// checkEmptyStageNotLost is called when a step reading a stage of its own
// session finds no partitions. It returns an error when the session's writers
// recorded rows to that stage, so the step fails instead of being skipped.
//
// When the record cannot be read (a database whose update_db has not created
// the table yet, or any other query error) it logs and returns nil: the step is
// skipped as before, so the check works in either deployment order and never
// stops a run for want of its own record.
func checkEmptyStageNotLost(ctx context.Context, dbpool *pgxpool.Pool, processName, sessionId string,
	inputChannelConfig *InputChannelConfig, stepId int, stepName string) error {
	if dbpool == nil || inputChannelConfig == nil || inputChannelConfig.Type != "stage" ||
		len(inputChannelConfig.FileKey) > 0 || len(strings.TrimSpace(inputChannelConfig.ReadStepId)) == 0 {
		return nil
	}
	readStepId := inputChannelConfig.ReadStepId
	rows, err := stageRowsWritten(ctx, dbpool, processName, sessionId, readStepId)
	if err != nil {
		log.Printf("%s WARNING: could not check the rows written to stage step_id=%s before skipping step %d - %s: %v",
			sessionId, readStepId, stepId, stepName, err)
		return nil
	}
	if rows > 0 {
		return fmt.Errorf("step %d - %s: its input stage step_id=%s has no partitions, but the steps writing it "+
			"recorded %d rows to it in session %s: the stage was lost (for example an upload that left empty objects), "+
			"so the step is not skipped", stepId, stepName, readStepId, rows, sessionId)
	}
	return nil
}
