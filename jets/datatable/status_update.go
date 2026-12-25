package datatable

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/artisoft-io/jetstore/jets/compute_pipes"
	"github.com/artisoft-io/jetstore/jets/reportedevent"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The delegate that actually perform the status update
// Required Env variable:
// JETS_DSN_SECRET
// JETS_REGION
// JETS_BUCKET
// JETS_s3_INPUT_PREFIX
// CPIPES_STATUS_NOTIFICATION_ENDPOINT
// CPIPES_STATUS_NOTIFICATION_ENDPOINT_JSON
// CPIPES_CUSTOM_FILE_KEY_NOTIFICATION
// CPIPES_START_NOTIFICATION_JSON
// CPIPES_COMPLETED_NOTIFICATION_JSON
// CPIPES_FAILED_NOTIFICATION_JSON

// Status Update command line arguments
// When used as a delegate from apiserver Dbpool is non nil
// and then the connection properties (AwsDsnSecret, DbPoolSize, UsingSshTunnel, AwsRegion)
// are not needed.
type StatusUpdate struct {
	CpipesMode               bool
	CpipesEnv                map[string]any
	UsingSshTunnel           bool
	Dbpool                   *pgxpool.Pool
	PeKey                    int
	SessionId                string
	Status                   string
	FileKey                  string
	FailureDetails           string
	FailureClass             string
	FailureSource            string
	NotifyApiGatewayOverride string
	// OnlyIfSubmitted makes CoordinateWork record nothing unless the run is still
	// submitted. Set for a run recorded from its execution's status change event
	// (execution_status_event.go): the execution may have ended while its own status
	// update ran, or the sweep may have marked the run timed_out already. The status
	// write is the claim (claimStatus), so of that update and the run's own, running
	// at once, one records the run and the other records nothing.
	OnlyIfSubmitted bool
}

// statusClaimHook, when set, runs just before CoordinateWork's status write; a test sets
// it to order two status updates of one run.
var statusClaimHook func(ca *StatusUpdate)

// failureInfo is what updateStatus records about a failure: the prose, the class
// the platform computed and the decoder arm that produced the prose. See
// failure_details.go.
func (ca *StatusUpdate) failureInfo() *FailureInfo {
	return &FailureInfo{
		Details: ca.FailureDetails,
		Class:   ca.FailureClass,
		Source:  ca.FailureSource,
	}
}

// Support Functions
// --------------------------------------------------------------------------------------
func getStatusCount(dbpool *pgxpool.Pool, pipelineExecutionKey int) (map[string]int, error) {
	statusCountMap := make(map[string]int)
	var status string
	var count int
	stmt := "SELECT count(*) AS count, status FROM jetsapi.pipeline_execution_details WHERE pipeline_execution_status_key=$1 GROUP BY status"
	rows, err := dbpool.Query(context.Background(), stmt, pipelineExecutionKey)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return statusCountMap, nil
		}
		return statusCountMap, fmt.Errorf("QueryRow on pipeline_execution_details failed: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		// scan the row
		if err = rows.Scan(&count, &status); err != nil {
			return nil, err
		}
		statusCountMap[status] = count
	}

	return statusCountMap, nil
}
func getOutputRecordCount(dbpool *pgxpool.Pool, pipelineExecutionKey int) int64 {
	var count sql.NullInt64
	err := dbpool.QueryRow(context.Background(),
		"SELECT SUM(output_records_count) FROM jetsapi.pipeline_execution_details WHERE pipeline_execution_status_key=$1",
		pipelineExecutionKey).Scan(&count)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0
		}
		log.Fatalf("QueryRow on pipeline_execution_details to get nbr of output records failed: %v", err)
	}
	return count.Int64
}
func GetOutputTables(dbpool *pgxpool.Pool, pipelineExecutionKey int) ([]string, error) {
	outTables := make([]string, 0)
	err := dbpool.QueryRow(context.Background(),
		`SELECT pc.output_tables 
		 FROM jetsapi.process_config pc, jetsapi.pipeline_execution_status pe 
		 WHERE pc.process_name = pe.process_name AND pe.key = $1`,
		pipelineExecutionKey).Scan(&outTables)
	if err != nil {
		return nil, fmt.Errorf("while query output_tables from process_config: %v", err)
	}
	return outTables, nil
}

// getNodeErrorMessage returns the error message recorded by the first node that failed,
// or, when none did, by the first node the kill switch stopped; empty when no such node
// recorded one. Until release 4.1.26 it read failed nodes only, and a node the kill
// switch stops records "interrupted".
func getNodeErrorMessage(dbpool *pgxpool.Pool, pipelineExecutionKey int) (string, error) {
	var errMessage string
	err := dbpool.QueryRow(context.Background(),
		`SELECT error_message FROM jetsapi.pipeline_execution_details
		 WHERE pipeline_execution_status_key = $1 AND status IN ('failed', 'interrupted')
		   AND error_message <> ''
		 ORDER BY status = 'failed' DESC, last_update, key LIMIT 1`,
		pipelineExecutionKey).Scan(&errMessage)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", fmt.Errorf("QueryRow on pipeline_execution_details to get the node error message failed: %v", err)
	}
	return errMessage, nil
}

// mergeFailureDetails puts the error recorded by the failed node ahead of the failure details
// received from the state machine. When the node ran as an ecs task, the state machine only has
// the task stopped reason, e.g. "Essential container in task exited", not the actual error.
// When the node ran as a lambda, the failure details already carry the error.
func mergeFailureDetails(nodeErrMessage, failureDetails string) string {
	switch {
	case len(nodeErrMessage) == 0:
		return failureDetails
	case len(failureDetails) == 0 || strings.Contains(nodeErrMessage, failureDetails):
		return nodeErrMessage
	case strings.Contains(failureDetails, nodeErrMessage):
		return failureDetails
	default:
		return fmt.Sprintf("%s (%s)", nodeErrMessage, failureDetails)
	}
}

// applyNodeErrorMessage merges the failed node's error into the failure details,
// the failure source then says the details are no longer only the decoded text.
func (ca *StatusUpdate) applyNodeErrorMessage(nodeErrMessage string) {
	failureDetails := mergeFailureDetails(nodeErrMessage, ca.FailureDetails)
	if failureDetails != ca.FailureDetails {
		ca.FailureDetails = failureDetails
		ca.FailureSource = FailureSourceNodeErrorMessage
	}
}

// The status write is a claim
// ---------------------------
// Two status updates of one run can run at once: the run's own, from its state machine's
// last task, and the one the execution end rule sends when the execution times out while
// that task runs (execution_status_event.go). Until 2026-12-20 the second read the run's
// status and then wrote its own, so both could record the run, the last write winning the
// status and both writing the failed-run metric, the coordinator map, the loader status and
// the registrations. Now the write itself is conditional, in one statement: the update whose
// write changes the row records the run, and the other changes nothing and stops there.
//
//   - claimIfSubmitted, the execution end's: the run is still submitted. A run already
//     recorded, or one the sweep marked timed_out (timeOutSubmittedSQL), is left as it is.
//   - claimIfUnrecorded, the run's own: no status update has recorded the run yet, completed
//     or failed. A run the sweep marked timed_out is recorded over, as it always was.
//
// The run's own update recorded over any status until then, and a run is recorded once by
// its state machine, so the second condition changes only a run already recorded.
const (
	claimIfSubmitted  = `status = 'submitted'`
	claimIfUnrecorded = `(status IS NULL OR status NOT IN ('completed', 'failed'))`
)

// updateStatus records the run's terminal status and, when the run carries one,
// the failure, whatever the run's status. failure is nil for the statuses that have none,
// and the three failure columns are then left null together rather than half written.
// CoordinateWork claims the run instead (claimStatus).
func updateStatus(dbpool *pgxpool.Pool, pipelineExecutionKey int, status string, failure *FailureInfo) error {
	_, err := claimStatus(dbpool, pipelineExecutionKey, status, failure, "TRUE")
	return err
}

// claimStatus is updateStatus if the run's status meets claim (claimIfSubmitted or
// claimIfUnrecorded), and reports whether it recorded the status.
func claimStatus(dbpool *pgxpool.Pool, pipelineExecutionKey int, status string, failure *FailureInfo,
	claim string) (bool, error) {
	// Record the status of the pipeline execution
	log.Printf("Inserting status '%s' to pipeline_execution_status table", status)
	var failureDetails, failureClass, failureSource *string
	if failure != nil {
		failureDetails = &failure.Details
		failureClass = &failure.Class
		failureSource = &failure.Source
	}
	stmt := `UPDATE jetsapi.pipeline_execution_status
		SET (status, failure_details, failure_class, failure_source, last_update) = ($1, $2, $3, $4, DEFAULT)
		WHERE key = $5 AND ` + claim
	tag, err := dbpool.Exec(context.Background(), stmt, status, failureDetails, failureClass, failureSource,
		pipelineExecutionKey)
	if err != nil {
		return false, fmt.Errorf("error unable to set status in jetsapi.pipeline_execution status: %v", err)
	}
	return tag.RowsAffected() == 1, nil
}

// statusClaim is the condition of ca's status write (claimStatus).
func (ca *StatusUpdate) statusClaim() string {
	if ca.OnlyIfSubmitted {
		return claimIfSubmitted
	}
	return claimIfUnrecorded
}

// outputsAreUsable reports whether a run that ended with status, as
// CoordinateWork computes it, produced outputs the next process may read, and
// so whether they are registered in input_registry. A failed run's outputs are
// not, and that is also what a run with a worker that failed or that the kill
// switch stopped is. Its callers pass the status CoordinateWork has just
// computed, "completed" or "failed", never a status read from
// pipeline_execution_status. Until release 4.1.26 it accepted "recovered" and
// "errors" and refused "interrupted", three statuses CoordinateWork no longer
// computes.
func outputsAreUsable(status string) bool {
	return status == "completed"
}

// Package Main Functions
// --------------------------------------------------------------------------------------
func (ca *StatusUpdate) ValidateArguments() []string {
	var errMsg []string
	if ca.Status == "" {
		errMsg = append(errMsg, "Status must be provided (-status).")
	}
	if ca.PeKey < 0 {
		errMsg = append(errMsg, "Pipeline Execution Status key must be provided (-peKey).")
	}
	if ca.Dbpool == nil {
		errMsg = append(errMsg, "db connection must be provided to StatusUpdate")
	}
	// Check we have required env var
	if os.Getenv("JETS_s3_INPUT_PREFIX") == "" {
		errMsg = append(errMsg, "Env var JETS_s3_INPUT_PREFIX must be provided (used when register domain table for file key prefix).")
	}

	log.Println("Status Update Arguments:")
	log.Println("----------------")
	log.Println("Got argument: usingSshTunnel", ca.UsingSshTunnel)
	log.Println("Got argument: peKey", ca.PeKey)
	log.Println("Got argument: status", ca.Status)
	log.Println("Got argument: fileKey", ca.FileKey)
	log.Println("Got argument: failureDetails", ca.FailureDetails)
	log.Println("Got argument: failureClass", ca.FailureClass)
	log.Println("Got argument: failureSource", ca.FailureSource)
	log.Println("Got argument: cpipesMode", ca.CpipesMode)
	log.Println("Got argument: cpipesEnv", ca.CpipesEnv)
	log.Println("Got argument: notify_api_gateway_override", ca.NotifyApiGatewayOverride)
	log.Println("env JETS_s3_INPUT_PREFIX:", os.Getenv("JETS_s3_INPUT_PREFIX"))
	log.Println("env CPIPES_STATUS_NOTIFICATION_ENDPOINT:", os.Getenv("CPIPES_STATUS_NOTIFICATION_ENDPOINT"))
	log.Println("env CPIPES_STATUS_NOTIFICATION_ENDPOINT_JSON:", os.Getenv("CPIPES_STATUS_NOTIFICATION_ENDPOINT_JSON"))
	log.Println("env CPIPES_CUSTOM_FILE_KEY_NOTIFICATION:", os.Getenv("CPIPES_CUSTOM_FILE_KEY_NOTIFICATION"))
	log.Println("env CPIPES_START_NOTIFICATION_JSON:", os.Getenv("CPIPES_START_NOTIFICATION_JSON"))
	log.Println("env CPIPES_COMPLETED_NOTIFICATION_JSON:", os.Getenv("CPIPES_COMPLETED_NOTIFICATION_JSON"))
	log.Println("env CPIPES_FAILED_NOTIFICATION_JSON:", os.Getenv("CPIPES_FAILED_NOTIFICATION_JSON"))
	log.Println("env JETS_DSN_SECRET:", os.Getenv("JETS_DSN_SECRET"))

	return errMsg
}

// SchemaProviderShort is a struct to unmarshal the main input schema provider
// with only the fields needed for status update and notification.
// Also for updating the process map coordination if used (pipeline_coordinator_map tbl).
type SchemaProviderShort struct {
	NotifyApiGatewayOverride         string            `json:"notify_api_gateway_override,omitempty"`
	RequestID                        string            `json:"request_id,omitempty"`
	NotificationTemplatesOverrides   map[string]string `json:"notification_templates_overrides"`
	NotificationRoutingOverridesJson string            `json:"notification_routing_overrides_json"`
}

func (ca *StatusUpdate) CoordinateWork() error {
	// Expecting to have an open db connection
	if ca.Dbpool == nil {
		return fmt.Errorf("error: StatusUpdate.CoordinateWork is expecting to have an opened db connections")
	}

	// A first look, so that a run already recorded costs no more than this read; the
	// claim is the status write (claimStatus).
	if ca.OnlyIfSubmitted {
		var status string
		err := ca.Dbpool.QueryRow(context.Background(),
			`SELECT status FROM jetsapi.pipeline_execution_status WHERE key = $1`, ca.PeKey).Scan(&status)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			log.Printf("No pipeline_execution_status row with key %d: nothing to record\n", ca.PeKey)
			return nil
		case err != nil:
			return fmt.Errorf("while reading the status of pipeline_execution_status key %d: %v", ca.PeKey, err)
		case status != "submitted":
			log.Printf("The run with pipeline_execution_status key %d is already %s: not recorded %s\n",
				ca.PeKey, status, ca.Status)
			return nil
		}
	}

	// Need to get the main input schema provider:
	// 	- to see if there is an override on the notification template,
	//	- to see if this pipeline execution is linked to a pipeeline map coordination (pipeline_coordinator_map),
	// 	- to register db_table as input source when specified by env var ${REGISTER_DB_TABLE}
	// Getting session id as well, so doing the call even if apiEndpoint is not specified
	schemaProviderJson, sessionId, err := GetSchemaProviderJsonFromPipelineKey(ca.Dbpool, ca.PeKey)
	if err != nil {
		return fmt.Errorf("while getting schema provider json from pipeline_execution_status: %v", err)
	}
	ca.SessionId = sessionId
	// A compute pipes run with no cpipes env: its execution ended (OnlyIfSubmitted), or its
	// sharding start failed. Until 2026-12-20 only the first.
	ca.recoverLoaderEnv(sessionId, schemaProviderJson)
	caOverride := ca.NotifyApiGatewayOverride
	var schemaProvider *SchemaProviderShort
	if len(schemaProviderJson) > 0 {
		schemaProvider = &SchemaProviderShort{}
		err = json.Unmarshal([]byte(schemaProviderJson), schemaProvider)
		if err != nil {
			log.Panicf("%s while unmarshalling schema provider json: %v\n", sessionId, err)
		}
		override := schemaProvider.NotifyApiGatewayOverride
		switch {
		case len(caOverride) == 0 && len(override) > 0:
			ca.NotifyApiGatewayOverride = override
		case caOverride == "default" && len(override) > 0:
			ca.NotifyApiGatewayOverride = override
		case override == "no_notifications":
			ca.NotifyApiGatewayOverride = override
		}
	}
	log.Printf("%s Status '%s' for %s with notification override '%s'\n", sessionId, ca.Status, ca.FileKey,
		ca.NotifyApiGatewayOverride)

	// The workers' statuses, read before the notification so that it and every
	// reader after it see the run's outcome. An error is returned once the
	// notification is sent, as it was when the read came after it.
	statusCountMap, countErr := getStatusCount(ca.Dbpool, ca.PeKey)

	// A worker that recorded "failed", or "interrupted" when the kill switch
	// stopped its node, returned its error, so its Lambda or ECS task failed
	// and the state machine passes "failed": no map of build_cpipes_sm.go
	// tolerates a failed item or retries one. A dev-mode run passes "failed"
	// too, the local driver exiting on the node's error. The run is failed: its
	// outputs are partial and the next step did not run. Should a run reach
	// here on the success path with such a worker, it is failed all the same.
	// Until release 4.1.26 the switch below had an "interrupted" arm and a
	// "recovered" arm, a failed worker on the success path, which only that
	// path could reach. "recovered" was a map retrying a failed item and the
	// retry succeeding, and no map has retried one since 2024-07-08; a run
	// recorded so before then still displays and filters as it did.
	if countErr == nil && ca.Status != "failed" &&
		(statusCountMap["failed"] > 0 || statusCountMap["interrupted"] > 0) {
		log.Printf("%s %d node(s) failed and %d stopped by the kill switch on the success path: the run is failed\n",
			sessionId, statusCountMap["failed"], statusCountMap["interrupted"])
		ca.Status = "failed"
	}

	// Report the error of the failed node, or of the node the kill switch
	// stopped, rather than only what the state machine got, before the
	// notification so it carries it as well
	if ca.Status == "failed" {
		nodeErrMessage, err := getNodeErrorMessage(ca.Dbpool, ca.PeKey)
		if err != nil {
			log.Printf("%s WARNING %v\n", sessionId, err)
		} else {
			ca.applyNodeErrorMessage(nodeErrMessage)
		}
	}

	// NOTE 2024-05-13 Added Notification to API Gateway via env var CPIPES_STATUS_NOTIFICATION_ENDPOINT
	// or CPIPES_STATUS_NOTIFICATION_ENDPOINT_JSON
	// Ignore if the notification fails.
	//
	// Since 2026-12-20 it is sent once the status is recorded, so that a status update that
	// loses the claim (claimStatus) sends none; until then it was sent before the status
	// write. A status update that records nothing because it could not read the workers or
	// write the status sends it all the same, as it did.

	// Record the run's status in pipeline_execution_status
	if countErr != nil {
		ca.notifyApiGateway(schemaProvider)
		return countErr
	}
	// runStatus is the status this function computed and recorded. Until
	// 2026-10-27 it was not always ca.Status: the "interrupted" arm recorded
	// "interrupted" and left ca.Status holding whatever the state machine passed
	// in, which on the success path is "completed", so input_loader_status
	// recorded an interrupted run as completed and its partial outputs were
	// registered. Every arm now sets ca.Status, so the two agree and the
	// readers below see the run's outcome. The manifest branch reads runStatus.
	// A run with a worker that failed or that the kill switch stopped is
	// "failed" (above).
	//
	// Until release 4.1.26 the switch had an "errors" arm, a worker recorded
	// "errors". Only the rules server and the loader wrote that worker status,
	// and both were removed in release 3.1.0; the compute pipes nodes write
	// "completed", "interrupted" or "failed", and a rule execution error is a
	// row of process_errors on a completed worker. A run recorded "errors"
	// before then still displays and filters as it did.
	if statusClaimHook != nil {
		statusClaimHook(ca)
	}
	var runStatus string
	var recorded bool
	switch {
	case ca.Status == "failed":
		runStatus = "failed"
		recorded, err = claimStatus(ca.Dbpool, ca.PeKey, "failed", ca.failureInfo(), ca.statusClaim())

	default:
		ca.Status = "completed"
		runStatus = "completed"
		recorded, err = claimStatus(ca.Dbpool, ca.PeKey, "completed", nil, ca.statusClaim())
	}
	if err != nil {
		ca.notifyApiGateway(schemaProvider)
		err = fmt.Errorf("while updating process execution status: %v", err)
		log.Printf("%s %s\n", sessionId, err)
		return err
	}
	if !recorded {
		// Another status update recorded the run first, or the sweep marked it timed_out
		// (a claimIfSubmitted update): this one records nothing more.
		log.Printf("%s The run with pipeline_execution_status key %d was recorded by another status update: not recorded %s\n",
			sessionId, ca.PeKey, runStatus)
		return nil
	}
	ca.notifyApiGateway(schemaProvider)
	// The failed-run metric the stack's pipeline alarms watch, once the status is
	// recorded (run_failed_metric.go)
	ca.emitFailedRunMetric(sessionId, runStatus)

	// The run manifest: what the run's document declared, and what the run
	// wrote for each declaration.
	//
	// **The branch is here, immediately after the status was computed, and
	// that placement is the whole of the guard.** This Lambda is invoked on the
	// error path as well as the success path -- runErrorStatusLambdaTask and
	// runSuccessStatusLambdaTask are the same object (build_cpipes_sm.go) -- so
	// a producer that writes before branching writes a manifest for a run that
	// failed, which is the one outcome a manifest exists to make impossible.
	// Of the two statuses this switch computes, "failed" leaves no manifest.
	// A run with a worker that failed is "failed" whichever path the state
	// machine took (above), and such a run is exactly the half-written prefix
	// the manifest is meant to make detectable.
	//
	// **Additive, in InsertChannelExecutionDetails' own shape**: the error is
	// logged and the run is not failed for it, because a pipeline that ran
	// correctly must not be reported failed because an observability write did
	// not land. One difference is worth naming and is why the log line says so:
	// a missing channel detail row is detectable by arithmetic downstream
	// (sum(child) != parent), and a missing manifest is indistinguishable from
	// a run that never completed. **So it is reported (reported_event) too.**
	if ca.CpipesMode && runStatus == "completed" {
		if err := compute_pipes.WriteRunManifest(context.Background(), ca.Dbpool, sessionId,
			runStatus); err != nil {
			ca.reportWarning(sessionId, reportedevent.RunManifestNotWritten, fmt.Sprintf("NO RUN MANIFEST was written "+
				"for this completed run, and nothing downstream can tell that from a run that did not complete: %v",
				err), map[string]any{"error": err.Error()})
		}
	}

	var isJetsLoader bool

	if ca.CpipesMode {
		// Put cpipes run stats in cpipes_execution_status_details table
		// this is to track file size and help set the thresholds for nbr_nodes (nbr_nodes_lookup)
		if err = insertCpipesStatusDetails(context.Background(), ca.Dbpool, sessionId, ca.PeKey); err != nil {
			log.Printf("%s %s\n", sessionId, err)
			return err
		}
		// The run's main input count and span, on Pipeline Status: a failure is reported, the update goes on.
		if err := UpdateRunInputSummary(context.Background(), ca.Dbpool, ca.PeKey); err != nil {
			ca.reportWarning(sessionId, reportedevent.RunInputSummaryNotWritten, err.Error(), nil)
		}
		ilkey := ca.CpipesEnv["$INPUT_LOADER_STATUS_KEY"]
		if ilkey != nil {
			// Update input_loader_status since process is "Jets_Loader", whether or not
			// a worker finished (updateInputLoaderStatus, input_loader_status.go)
			err = updateInputLoaderStatus(context.Background(), ca.Dbpool, ca.Status, ca.FailureDetails, sessionId, ilkey)
			if err != nil {
				log.Printf("%s %s\n", sessionId, err)
				return err
			}
			// Register origin file to input_registry since process is "Jets_Loader".
			// A failed load has always registered its file and still does, the
			// load the kill switch stopped among them.
			isJetsLoader = true
			if outputsAreUsable(ca.Status) || ca.Status == "failed" {
				err = ca.RegisterFileInputSource()
				if err != nil {
					log.Printf("%s while registering file to input_registry: %v\n", sessionId, err)
					return fmt.Errorf("while registering file to input_registry: %v", err)
				}
			} else {
				// RegisterFileInputSource is where a loader run starts the pending
				// tasks, so a run that registers nothing starts them here.
				log.Printf("%s Not registering the file of a '%s' load in input_registry\n", sessionId, ca.Status)
				ctx := NewDataTableContext(ca.Dbpool, ca.UsingSshTunnel, ca.UsingSshTunnel, nil, nil)
				if err := ctx.StartPendingTasks(); err != nil {
					ca.reportWarning(sessionId, reportedevent.PendingTasksNotStarted, fmt.Sprintf("while starting pending task: %v", err), nil)
				}
			}
		}
	}

	// Register the run's outputs before the coordinator map counts the run as
	// finished: an output registered with the run's schema provider
	// (${REGISTER_DB_TABLE}) starts a chained run of the same map, whose row
	// must exist before the map can see it has no run left (startPostMapWhenDone).
	// The map is updated even when the registration fails, as it was before the
	// registration, and the registration's error is returned after.
	var registerErr error
	if !isJetsLoader {
		registerErr = ca.registerRunOutputs(sessionId, schemaProviderJson)
	}

	// Check if request_id of schema provider is linked to a pipeline_coordinator_map, if so
	// update the coordination status in pipeline_coordinator_map tbl based on
	// the status of the execution (failed, completed, etc).
	// Then kick off the post map pipeline execution if all the executions linked to the same request_id are
	// completed (entry in pipeline_coordinator_map_items).
	// The schema event of the post map pipeline is the schema_provider_json in the pipeline_coordinator_map tbl.
	if schemaProvider != nil && len(schemaProvider.RequestID) > 0 {
		err = ca.updatePipelineCoordinator(sessionId, schemaProvider)
		if err != nil {
			ca.reportError(sessionId, reportedevent.PipelineCoordinatorUpdateFailed,
				fmt.Sprintf("while updating pipeline coordinator: %v", err), map[string]any{"request_id": schemaProvider.RequestID})
			return err
		}
	}
	if registerErr != nil {
		return registerErr
	}

	// Lock the session in session_registry
	stmt := `
		INSERT INTO jetsapi.session_registry (
				source_type, 
				session_id, 
				client, 
				source_period_key, 
				month_period, 
				week_period, 
				day_period
			) (
				SELECT 
					'domain_table',
					pe.session_id,
					pe.client,
					pe.source_period_key,
				  sp.month_period, 
				  sp.week_period, 
				  sp.day_period
				FROM jetsapi.pipeline_execution_status pe,
					jetsapi.source_period sp
				WHERE pe.key = $1
					AND pe.source_period_key = sp.key
			)`
	_, err = ca.Dbpool.Exec(context.Background(), stmt, ca.PeKey)
	if err != nil {
		log.Printf("Failed locking the session, must be already locked: %v (ignoring the error)", err)
	}
	return nil
}

// recoverLoaderEnv gives a loader run's status update the loader's cpipes env when it has
// none, from the run's main input schema provider, schemaProviderJson. The sharding starter
// computes the env and puts it in the errorUpdate a later task's catch passes, so two status
// updates of a compute pipes run carry none:
//
//   - one made from the execution's status change event (execution_status_event.go), whose
//     arguments are the errorUpdate the apiserver passed in the execution input
//     (startStateMachine);
//   - the one the sharding start's own catch makes (runStartSharingTask, build_cpipes_sm.go),
//     which passes that same errorUpdate: the start failed before it computed the env.
//
// Until 2026-12-20 only the first was given the env, and a loader run whose sharding start
// failed wrote the server's failed-run metric and left its input_loader_status row as it was.
//
// A loader run's schema event is the one startLoader (pipeline_execution.go) registers, and
// its env is where the starter's cpipes env began (prepareCpipesEnv): the keys a loader run's
// failed status update reads ($INPUT_LOADER_STATUS_KEY, and those RegisterFileInputSource
// reads) are the event's. So the run takes the path its own failed status update takes: the
// loader's failed-run metric, input_loader_status, and the loaded file's registration.
//
// The env is given only when it names $INPUT_LOADER_STATUS_KEY, so a run that is not a loader
// run is recorded as before, with no env. $SESSIONID, which the starter adds, is the run's.
func (ca *StatusUpdate) recoverLoaderEnv(sessionId, schemaProviderJson string) {
	if !ca.CpipesMode || ca.CpipesEnv != nil || schemaProviderJson == "" {
		return
	}
	var provider struct {
		Env map[string]any `json:"env"`
	}
	if err := json.Unmarshal([]byte(schemaProviderJson), &provider); err != nil {
		log.Printf("%s WARNING the run's schema provider is not JSON, no loader env read from it: %v\n", sessionId, err)
		return
	}
	if provider.Env["$INPUT_LOADER_STATUS_KEY"] == nil {
		return
	}
	provider.Env["$SESSIONID"] = sessionId
	ca.CpipesEnv = provider.Env
	log.Printf("%s A loader run, input_loader_status key %v, read from its schema provider\n",
		sessionId, provider.Env["$INPUT_LOADER_STATUS_KEY"])
}

// registerRunOutputs starts the pending tasks and registers a run's outputs in
// input_registry, the domain tables of its process and, with
// ${REGISTER_DB_TABLE}, its db_table, starting the automated pipelines each is
// ready for. It is CoordinateWork's step for a run that is not a loader.
func (ca *StatusUpdate) registerRunOutputs(sessionId, schemaProviderJson string) error {
	// Check for pending tasks ready to start
	ctx := NewDataTableContext(ca.Dbpool, ca.UsingSshTunnel, ca.UsingSshTunnel, nil, nil)
	if err := ctx.StartPendingTasks(); err != nil {
		ca.reportWarning(sessionId, reportedevent.PendingTasksNotStarted, fmt.Sprintf("while starting pending task: %v", err), nil)
	}
	// Register outTables. Every failure below fails the status update after the
	// run's status was recorded, so it is reported too (reportError): nothing
	// else in the database would show it.
	outTables, err := GetOutputTables(ca.Dbpool, ca.PeKey)
	if err != nil {
		ca.reportError(sessionId, reportedevent.OutputRegistrationFailed, err.Error(), nil)
		return err
	}
	// Register out tables
	if outputsAreUsable(ca.Status) && len(outTables) > 0 && getOutputRecordCount(ca.Dbpool, ca.PeKey) > 0 {
		err = ca.RegisterDomainTables()
		if err != nil {
			ca.reportError(sessionId, reportedevent.OutputRegistrationFailed,
				fmt.Sprintf("while registering output tables: %v", err), map[string]any{"output_tables": outTables})
			return fmt.Errorf("while registering out tables to input_registry: %v", err)
		}
	}
	registerDbTable := ca.CpipesEnv["${REGISTER_DB_TABLE}"]
	log.Println("Env var ${REGISTER_DB_TABLE}:", registerDbTable)
	if registerDbTable != nil && outputsAreUsable(ca.Status) {
		doIt, err := utils.ToIntWithEnv(registerDbTable, ca.CpipesEnv)
		if err != nil {
			err := fmt.Errorf("%s while parsing ${REGISTER_DB_TABLE} value '%v' to int: %v. Will skip registering db_table to input_registry", sessionId, registerDbTable, err)
			ca.reportError(sessionId, reportedevent.OutputRegistrationFailed, err.Error(), nil)
			return err
		}
		if doIt != 0 {
			// Register db_table and session in input_registry
			err = ca.RegisterDbTableInputSource(schemaProviderJson)
			if err != nil {
				ca.reportError(sessionId, reportedevent.OutputRegistrationFailed,
					fmt.Sprintf("while registering db_table to input_registry: %v", err), map[string]any{"source_type": "db_table"})
				return fmt.Errorf("while registering db_table to input_registry: %v", err)
			}
		} else {
			log.Printf("%s Skipping registering db_table to input_registry since ${REGISTER_DB_TABLE} is set to %v which is not a non zero int", sessionId, registerDbTable)
		}
	}
	return nil
}

// cpipesStatusDetailsStmt inserts a run's rows of cpipes_execution_status_details,
// one per step, from the run's worker rows that are no longer in progress.
// %[1]s is the inserted step index column, %[2]s its value, %[3]s the step's
// grouping and %[4]s the order the rows are inserted in, so that their keys
// follow the steps; %[5]s are the inserted totals of errors and %[6]s their values
// (cpipesStatusDetailsShapes).
//
// **A step is its cpipes_step_index and its cpipes_step_id, since release
// 4.1.26.** cpipes_step_id is the step a worker read from, so two steps that
// read the same step were one row, their nodes and counts summed. A worker row
// written before the step index was recorded has none, and the rows of a run
// with none group by cpipes_step_id alone, as before (GROUP BY puts NULLs
// together). The row carries the step index too, so two steps that read the
// same step are told apart in the table, not only by the order of their keys.
const cpipesStatusDetailsStmt = `
		INSERT INTO jetsapi.cpipes_execution_status_details (
				session_id,
				process_name,%[1]s
				cpipes_step_id,
				nbr_nodes,
				total_input_files_size_mb,
				total_input_records_count,
				total_input_bad_records_count,%[5]s
				total_output_records_count
			) (
				SELECT 
					ped.session_id,
					pe.process_name,%[2]s
					ped.cpipes_step_id,
					count(*) AS nbr_nodes,
					sum(ped.input_files_size_mb) AS total_input_files_size_mb,
					sum(ped.input_records_count) AS total_input_records_count,
					sum(ped.input_bad_records_count) AS total_input_bad_records_count,%[6]s
					sum(ped.output_records_count) AS total_output_records_count
				FROM jetsapi.pipeline_execution_details ped,
					jetsapi.pipeline_execution_status pe
				WHERE ped.pipeline_execution_status_key = $1
					AND ped.status != 'in progress'
					AND ped.pipeline_execution_status_key = pe.key
				GROUP BY %[3]s
					ped.session_id,
					pe.process_name
				ORDER BY %[4]s
			)`

// cpipesStatusDetailsShapes are the statements insertCpipesStatusDetails tries,
// in order, each when the one before refers to a column the database lacks:
// the step index recorded and grouped by, with the step's errors; the same
// without the errors, on a database whose update_db has not added the errors and
// rejected records columns (release 4.1.32); grouped by but not recorded, on a
// database whose update_db has added pipeline_execution_details.cpipes_step_index
// (release 4.1.26) and not cpipes_execution_status_details.cpipes_step_index;
// and grouped by cpipes_step_id alone, as before release 4.1.26.
var cpipesStatusDetailsShapes = []struct {
	stmt, warning string
}{
	{fmt.Sprintf(cpipesStatusDetailsStmt, "\n\t\t\t\tcpipes_step_index,", "\n\t\t\t\t\tped.cpipes_step_index,",
		"ped.cpipes_step_index, ped.cpipes_step_id,", "ped.cpipes_step_index NULLS LAST, ped.cpipes_step_id",
		"\n\t\t\t\ttotal_errors_count,\n\t\t\t\ttotal_rejected_records_count,",
		"\n\t\t\t\t\tsum(ped.errors_count) AS total_errors_count,"+
			"\n\t\t\t\t\tsum(ped.rejected_records_count) AS total_rejected_records_count,"), ""},
	{fmt.Sprintf(cpipesStatusDetailsStmt, "\n\t\t\t\tcpipes_step_index,", "\n\t\t\t\t\tped.cpipes_step_index,",
		"ped.cpipes_step_index, ped.cpipes_step_id,", "ped.cpipes_step_index NULLS LAST, ped.cpipes_step_id", "", ""),
		"pipeline_execution_details has no column errors_count or rejected_records_count, or " +
			"cpipes_execution_status_details no total of them (update_db has not run), " +
			"its rows are written without the errors"},
	{fmt.Sprintf(cpipesStatusDetailsStmt, "", "",
		"ped.cpipes_step_index, ped.cpipes_step_id,", "ped.cpipes_step_index NULLS LAST, ped.cpipes_step_id", "", ""),
		"cpipes_execution_status_details has no column cpipes_step_index (update_db has not run), " +
			"its rows are written without the step index"},
	{fmt.Sprintf(cpipesStatusDetailsStmt, "", "", "ped.cpipes_step_id,", "ped.cpipes_step_id", "", ""),
		"pipeline_execution_details has no column cpipes_step_index (update_db has not run), " +
			"cpipes_execution_status_details groups the steps by cpipes_step_id alone"},
}

// insertCpipesStatusDetails writes the run peKey's rows of
// cpipes_execution_status_details (cpipesStatusDetailsStmt). On a database
// whose update_db has not added the step index columns it falls back to the
// statements of cpipesStatusDetailsShapes and logs a warning: a status update
// must not fail for it.
func insertCpipesStatusDetails(ctx context.Context, dbpool *pgxpool.Pool, sessionId string, peKey int) error {
	var err error
	for i, shape := range cpipesStatusDetailsShapes {
		if i > 0 {
			log.Printf("%s WARNING: %s: %v", sessionId, shape.warning, err)
		}
		_, err = dbpool.Exec(ctx, shape.stmt, peKey)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42703" { // undefined_column
			break
		}
	}
	if err != nil {
		return fmt.Errorf("while inserting in jetsapi.cpipes_execution_status_details: %v", err)
	}
	return nil
}
