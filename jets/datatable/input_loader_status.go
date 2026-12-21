package datatable

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// A loader run's input_loader_status row
// --------------------------------------
// CoordinateWork records a loader run (the Jets_Loader pipeline) in its input_loader_status
// row, the row the File Loader Status screen shows: the run's status, its failure details as
// the error message, and the counts its workers read, from the run's rows of
// cpipes_execution_status_details (insertCpipesStatusDetails), written just before.
//
// A run none of whose workers finished has no such row: a run whose sharding start failed,
// so that no worker ran, and a run whose execution timed out with every worker still in
// progress. Until 2026-12-20 the update read the counts with UPDATE ... FROM
// cpipes_execution_status_details, which then matched no row, so the loader's status stayed
// what the load request wrote, submitted, with no error message. Now its status and error
// message are recorded all the same, and its counts are left as they were, empty for a run
// that read nothing. A run with the row is recorded as it was.

// inputLoaderStatusStmt records a loader run's status, error message and counts, the counts
// from the run's cpipes_execution_status_details.
const inputLoaderStatusStmt = `
	UPDATE jetsapi.input_loader_status
	SET
		status = $1,
		load_count = es.total_input_records_count,
		bad_row_count = es.total_input_bad_records_count,
		error_message = $2,
		last_update = DEFAULT
	FROM jetsapi.cpipes_execution_status_details AS es
	WHERE	es.session_id = $3
		AND input_loader_status.key = $4`

// inputLoaderStatusNoCountsStmt records a loader run's status and error message, for a run
// with no cpipes_execution_status_details row; its counts are left as they were.
const inputLoaderStatusNoCountsStmt = `
	UPDATE jetsapi.input_loader_status
	SET
		status = $1,
		error_message = $2,
		last_update = DEFAULT
	WHERE key = $3`

// updateInputLoaderStatus records the loader run sessionId in its input_loader_status row,
// key ilKey: status, failureDetails as the error message, and its counts when the run has a
// row of cpipes_execution_status_details.
func updateInputLoaderStatus(ctx context.Context, dbpool *pgxpool.Pool, status, failureDetails,
	sessionId string, ilKey any) error {
	tag, err := dbpool.Exec(ctx, inputLoaderStatusStmt, status, failureDetails, sessionId, ilKey)
	if err != nil {
		return fmt.Errorf("while updating input_loader_status status: %v", err)
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	if _, err = dbpool.Exec(ctx, inputLoaderStatusNoCountsStmt, status, failureDetails, ilKey); err != nil {
		return fmt.Errorf("while updating input_loader_status status: %v", err)
	}
	return nil
}
