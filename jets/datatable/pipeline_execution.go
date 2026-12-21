package datatable

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/compute_pipes"
	"github.com/artisoft-io/jetstore/jets/inputregistry"
	"github.com/artisoft-io/jetstore/jets/jetrules/rdf"
	"github.com/artisoft-io/jetstore/jets/pipelinehold"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// This file contains functions to update table pipeline_execution_status,
// mainly to start pipelines

// Size in GiB
type ThrottlingSpec struct {
	MaxConcurrentPipelines int `json:"max_concurrent"`
	MaxPipeline            int `json:"max_for_size"`
	Size                   int `json:"size"`
}

func (t ThrottlingSpec) String() string {
	return fmt.Sprintf(
		"ThrottlingSpec{MaxConcurrentPipelines:%d, MaxPipeline: %d, Size: %d}",
		t.MaxConcurrentPipelines, t.MaxPipeline, t.Size)
}

var throttlingConfig ThrottlingSpec
var cpipesTimeoutMin int

func init() {
	var err error
	tx := os.Getenv("JETS_CPIPES_SM_TIMEOUT_MIN")
	if len(tx) == 0 {
		cpipesTimeoutMin = 70
	} else {
		cpipesTimeoutMin, err = strconv.Atoi(tx)
		if err != nil {
			log.Println("Warning: Invalid JETS_CPIPES_SM_TIMEOUT_MIN, set to default of 60")
			cpipesTimeoutMin = 60
		}
		// Add 10 min to make sure it did timed out
		cpipesTimeoutMin += 10
	}
	tj := os.Getenv("JETS_PIPELINE_THROTTLING_JSON")
	if len(tj) == 0 {
		throttlingConfig = ThrottlingSpec{MaxConcurrentPipelines: 6}
	} else {
		err := json.Unmarshal([]byte(tj), &throttlingConfig)
		log.Println("Got JETS_PIPELINE_THROTTLING_JSON:", throttlingConfig.String())
		if err != nil {
			log.Printf("while unmarshalling JETS_PIPELINE_THROTTLING_JSON: %v\n", err)
			log.Println("A default value will be used.")
			throttlingConfig = ThrottlingSpec{MaxConcurrentPipelines: 6}
		}
	}
}

type PendingTask struct {
	Key                  int64
	MainInputRegistryKey sql.NullInt64
	MainInputFileKey     sql.NullString
	StateMachineName     string
	Client               string
	ProcessName          string
	SessionId            string
	Status               string
	UserEmail            string
	FileSize             sql.NullInt64
}

// validateCommandArg guards against option-style argument injection.
// The task fields below are passed as arguments to external commands
// (run_reports, local_test_driver) and to state machine inputs that
// ultimately execute those commands. exec.Command does not invoke a shell,
// so shell metacharacters are not a concern, but a value beginning with '-'
// could be interpreted as a flag/option by the invoked program. Reject such
// values (and empty values) to prevent argument injection.
func validateCommandArg(name, value string) error {
	if value == "" {
		return fmt.Errorf("invalid %s: value must not be empty", name)
	}
	if strings.HasPrefix(value, "-") {
		return fmt.Errorf("invalid %s: value must not start with '-'", name)
	}
	return nil
}

// validateForCommand validates the PendingTask fields that are used to build
// command-line arguments, preventing option-style argument injection.
func (task *PendingTask) validateForCommand() error {
	if err := validateCommandArg("client", task.Client); err != nil {
		return err
	}
	if err := validateCommandArg("process_name", task.ProcessName); err != nil {
		return err
	}
	if err := validateCommandArg("session_id", task.SessionId); err != nil {
		return err
	}
	if err := validateCommandArg("file_key", task.MainInputFileKey.String); err != nil {
		return err
	}
	return nil
}

// Insert into pipeline_execution_status and in loader_execution_status
func (ctx *DataTableContext) InsertPipelineExecutionStatus(dataTableAction *DataTableAction,
	irow int, results *map[string]any, token string) (peKey int, httpStatus int, err error) {

	var processName, devModeCode, stateMachineName string
	httpStatus = http.StatusOK
	sqlStmt, ok := sqlInsertStmts[dataTableAction.FromClauses[0].Table]
	if !ok {
		httpStatus = http.StatusBadRequest
		err = errors.New("error: unknown table")
		return
	}

	row := make([]any, len(sqlStmt.ColumnKeys))
	var status, sessionId string
	sessionId, ok = dataTableAction.Data[irow]["session_id"].(string)
	if !ok {
		httpStatus = http.StatusBadRequest
		err = errors.New("error: missing session_id to insert in table pipeline_execution_status")
		return
	}
	status, ok = dataTableAction.Data[irow]["status"].(string)
	if !ok {
		// hum, this is not expected, let's put the expected default
		status = "submitted"
		dataTableAction.Data[irow]["status"] = status
	}

	// The fields a submitted run's start reads from the request, checked here,
	// before anything is read or written. Unchecked, a missing file_key let the
	// row be inserted and then panicked the handler at the start, leaving a
	// submitted run that nothing would start.
	//
	// main_input_registry_key is read here too, for the same reason: it was
	// parsed only after the insert, so a start without it answered 500 with the
	// run committed. It is stored back as an int64, so the lookup, the insert and
	// the start read one value: a JSON number arrives as a float64, and one of
	// 1,000,000 or more was formatted 1e+06 and failed the start's ParseInt.
	var startFields map[string]string
	var mainInputRegistryKey int64
	if strings.HasSuffix(dataTableAction.FromClauses[0].Table, "pipeline_execution_status") {
		if v := dataTableAction.Data[irow]["main_input_registry_key"]; v != nil {
			mainInputRegistryKey, err = registryKeyOf(v)
			if err != nil {
				httpStatus = http.StatusBadRequest
				err = fmt.Errorf("error: main_input_registry_key in request to start a pipeline: %v", err)
				return
			}
			dataTableAction.Data[irow]["main_input_registry_key"] = mainInputRegistryKey
		}
	}
	if dataTableAction.FromClauses[0].Table == "pipeline_execution_status" && status == "submitted" {
		startFields, err = requiredStrings(dataTableAction.Data[irow], "file_key", "client", "user_email")
		if err != nil {
			httpStatus = http.StatusBadRequest
			return
		}
		if dataTableAction.Data[irow]["main_input_registry_key"] == nil {
			httpStatus = http.StatusBadRequest
			err = errors.New("error: missing main_input_registry_key in request to start a pipeline")
			return
		}
	}

	switch {
	case strings.HasSuffix(dataTableAction.FromClauses[0].Table, "pipeline_execution_status"):
		inputRegistryKey := dataTableAction.Data[irow]["main_input_registry_key"]
		if inputRegistryKey != nil {
			var inSessionId string
			var requestId sql.NullString
			// A live registration: a run is not started on one whose session was
			// deleted (marked), whose data is gone.
			var live string
			live, err = inputregistry.LiveRelation(context.Background(), ctx.Dbpool)
			if err != nil {
				log.Printf("While getting the live input_registry relation: %v", err)
				httpStatus = http.StatusInternalServerError
				err = errors.New("error while reading from a table")
				return
			}
			stmt := "SELECT session_id, request_id FROM " + live + " WHERE key = $1"
			err = ctx.Dbpool.QueryRow(context.Background(), stmt, inputRegistryKey).Scan(&inSessionId, &requestId)
			if err != nil {
				log.Printf("While getting session_id, request_id from input_registry for inserting in table %s: %v", dataTableAction.FromClauses[0].Table, err)
				httpStatus = http.StatusInternalServerError
				err = errors.New("error while reading from a table")
				return
			}
			dataTableAction.Data[irow]["input_session_id"] = inSessionId
			dataTableAction.Data[irow]["request_id"] = requestId.String
		}
		// Bind the run to the workspace it is being submitted under. Stamped here
		// rather than taken from the request: the caller is a browser and the
		// workspace is a property of the deployment. See workspace_binding.go.
		setWorkspaceBinding(ctx.Dbpool, dataTableAction.Data[irow])
		// The process's devmode_code, which a workstation run reads
		// (runPipelineLocally), and its state_machine_name, which a deployment
		// starts (startStateMachine).
		processName, ok = dataTableAction.Data[irow]["process_name"].(string)
		if !ok {
			httpStatus = http.StatusBadRequest
			err = errors.New("missing column process_name in request")
			return
		}
		stmt := "SELECT devmode_code, state_machine_name FROM jetsapi.process_config WHERE process_name = $1"
		err = ctx.Dbpool.QueryRow(context.Background(), stmt, processName).Scan(&devModeCode, &stateMachineName)
		if err != nil {
			httpStatus = http.StatusInternalServerError
			err = fmt.Errorf("while getting devModeCode, stateMachineName from process_config WHERE process_name = '%v': %v", processName, err)
			return
		}
		// A run that is to start names a state machine JetStore has, or it is
		// refused here, before its row is written, on a workstation too. Before,
		// the row was inserted and the start failed after it, leaving a submitted
		// run that nothing ran until it timed out.
		if status == "submitted" || status == "pending" {
			if err = checkStateMachineName(processName, stateMachineName); err != nil {
				httpStatus = http.StatusBadRequest
				return
			}
		}
		// Likewise a run a workstation is to start names a devmode code it
		// runs. Before, a code of the removed server path inserted the row and
		// then failed the run, and any other value marked it completed having
		// run nothing.
		if ctx.DevMode && status == "submitted" {
			if err = checkDevModeCode(processName, devModeCode); err != nil {
				httpStatus = http.StatusBadRequest
				return
			}
		}

		// The pipeline hold (jets/pipelinehold): while it is on, a run that
		// was to start waits as pending instead, whatever SkipThrottling
		// says, and StartPendingTasks starts it once the hold is released.
		// After the checks above, so a run refused there is refused under
		// a hold too.
		if !ctx.DevMode && status == "submitted" && pipelineHeld(context.Background()) {
			log.Printf("Pipeline starts are on hold: session %s of %s waits as pending", sessionId, processName)
			status = "pending"
			dataTableAction.Data[irow]["status"] = status
		}

		// Check for pipeline throttling
		fileKey, ok := dataTableAction.Data[irow]["file_key"].(string)
		if !ok {
			// hum, unusual but not impossible
			dataTableAction.SkipThrottling = true
		}
		if !ctx.DevMode && !dataTableAction.SkipThrottling && status == "submitted" {

			// Put a lock on the stateMachineName
			var lockToken string
			lockToken, err = ctx.lockStateMachine(sessionId)
			if err != nil {
				httpStatus = http.StatusInternalServerError
				err = fmt.Errorf("while getting a lock on stateMachineName '%s': %v", stateMachineName, err)
				return
			}
			defer ctx.unlockStateMachine(lockToken)
			ok, err = ctx.checkThrottling(fileKey)
			if err != nil {
				httpStatus = http.StatusInternalServerError
				err = fmt.Errorf("while checking for throttling on stateMachineName '%s': %v", stateMachineName, err)
				return
			}
			if ok {
				status = "pending"
				dataTableAction.Data[irow]["status"] = status
			}
		}
	}
	// Proceed at doing the db update
	for jcol, colKey := range sqlStmt.ColumnKeys {
		row[jcol] = dataTableAction.Data[irow][colKey]
	}

	// fmt.Printf("Insert Row with stmt %s\n", sqlStmt.Stmt)
	// fmt.Printf("Insert Row on table %s: %v\n", dataTableAction.FromClauses[0].Table, row)
	// The insert runs in a transaction that, for a run reading an input session,
	// first takes that session's lock and refuses the run with 409 when the
	// session is queued for deletion or deleted (GuardInputSession, session_delete.go).
	// The throttling above and the start below stay outside it.
	var inputSessionId string
	if strings.HasSuffix(dataTableAction.FromClauses[0].Table, "pipeline_execution_status") {
		inputSessionId = sessionIdOf(dataTableAction.Data[irow]["input_session_id"])
	}
	peKey, httpStatus, err = ctx.insertStatusRow(sqlStmt.Stmt, row, inputSessionId)
	if err != nil && httpStatus == http.StatusConflict {
		log.Printf("While inserting in table %s: %v", dataTableAction.FromClauses[0].Table, err)
		return
	}
	if err != nil {
		log.Printf("While inserting in table %s: %v", dataTableAction.FromClauses[0].Table, err)
		if strings.Contains(err.Error(), "duplicate key value") {
			httpStatus = http.StatusConflict
			err = errors.New("duplicate key value")
			return
		} else {
			httpStatus = http.StatusInternalServerError
			err = fmt.Errorf("while inserting in table %s: %v", dataTableAction.FromClauses[0].Table, err)
			return
		}
	}

	// Post Processing Hook
	switch dataTableAction.FromClauses[0].Table {
	case "input_loader_status":
		httpStatus, err = ctx.startLoader(dataTableAction, irow, peKey, token)

	case "pipeline_execution_status":
		if status == "submitted" {
			task := &PendingTask{
				Key:                  int64(peKey),
				MainInputRegistryKey: sql.NullInt64{Int64: mainInputRegistryKey, Valid: true},
				MainInputFileKey:     sql.NullString{String: startFields["file_key"], Valid: true},
				StateMachineName:     stateMachineName,
				Client:               startFields["client"],
				ProcessName:          processName,
				SessionId:            sessionId,
				Status:               status,
				UserEmail:            startFields["user_email"],
				FileSize:             sql.NullInt64{},
			}
			err = ctx.startPipeline(devModeCode, task, results)
			if err != nil {
				httpStatus = http.StatusInternalServerError
				return
			}
		}
	}
	return
}

// registryKeyOf reads an input_registry key from a request row: a string of
// digits, a Go integer, or a JSON number, which the request decoder gives as a
// float64 (or a json.Number where it decodes with UseNumber). A float64 is read
// exactly, refused when it is not a whole number or is past the range a float64
// holds every integer of, rather than formatted with %v, which writes 1000000 as
// 1e+06.
func registryKeyOf(v any) (int64, error) {
	switch x := v.(type) {
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%q is not an integer", x)
		}
		return n, nil
	case json.Number:
		n, err := x.Int64()
		if err != nil {
			return 0, fmt.Errorf("%s is not an integer", x)
		}
		return n, nil
	case float64:
		const maxExact = 1 << 53
		if x != math.Trunc(x) || x > maxExact || x < -maxExact {
			return 0, fmt.Errorf("%v is not an integer key", x)
		}
		return int64(x), nil
	case int:
		return int64(x), nil
	case int32:
		return int64(x), nil
	case int64:
		return x, nil
	default:
		return 0, fmt.Errorf("a %T is not a key", v)
	}
}

// requiredStrings returns the named fields of a request row, refusing the row
// when one is missing or is not a string.
func requiredStrings(row map[string]any, keys ...string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		v, ok := row[k].(string)
		if !ok {
			return nil, fmt.Errorf("error: missing %s, or not a string, in request to start a pipeline", k)
		}
		out[k] = v
	}
	return out, nil
}

// sessionIdOf is a row's session id as text: "" for none.
func sessionIdOf(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	default:
		return fmt.Sprint(x)
	}
}

// insertStatusRow executes the insert of InsertPipelineExecutionStatus in a
// transaction, after GuardInputSession on inputSessionId. It answers 409 with the
// guard's error when the input session is queued for deletion or deleted, and
// otherwise returns the insert's error as it comes, for the caller to classify.
func (ctx *DataTableContext) insertStatusRow(stmt string, row []any, inputSessionId string) (peKey int, httpStatus int, err error) {
	bg := context.Background()
	httpStatus = http.StatusOK
	tx, err := ctx.Dbpool.Begin(bg)
	if err != nil {
		return
	}
	defer tx.Rollback(context.Background())
	if httpStatus, err = GuardInputSession(bg, tx, inputSessionId); err != nil {
		return
	}
	if strings.Contains(stmt, "RETURNING key") {
		err = tx.QueryRow(bg, stmt, row...).Scan(&peKey)
	} else {
		_, err = tx.Exec(bg, stmt, row...)
	}
	if err != nil {
		return
	}
	err = tx.Commit(bg)
	return
}

// ReportsSMTimeoutMin is the reports state machine's timeout, in minutes: fixed, unlike
// the cpipes state machines' JETS_CPIPES_SM_TIMEOUT_MIN. The stack sets it
// (BuildRunReportsSM, cdk/jetstore_one/stack/build_run_reports_sm.go), and
// TestTheSweepTakesTheReportsSMTimeout (cdk/jetstore_one) holds the two equal.
const ReportsSMTimeoutMin = 60

// reportsTimeoutMin is how long a reports run may stay submitted: the reports state
// machine's timeout, plus the 10 minutes cpipesTimeoutMin adds to make sure it did
// time out.
const reportsTimeoutMin = ReportsSMTimeoutMin + 10

// timeOutSubmittedSQL marks a run timed_out when it has stayed submitted longer than its
// state machine allows, and sets its last_update to the time-out: $2 seconds for a run of
// reportsSM, $1 seconds for any other, cpipesSM's and cpipesNativeSM's. A run says which
// state machine runs it by its process (process_config.state_machine_name, as
// StartPendingTasks reads it to start the run); a run whose process row is gone takes $1.
//
// The backstop since the stack's execution status rule (execution_status_event.go): a
// run whose execution timed out or was aborted is recorded failed by the status update,
// and is then no longer submitted.
const timeOutSubmittedSQL = `UPDATE jetsapi.pipeline_execution_status pe
	SET (status, last_update) = ('timed_out', DEFAULT)
	WHERE pe.status = 'submitted'
	  AND EXTRACT(EPOCH FROM AGE(NOW(), pe.last_update)) > CASE
	    WHEN (SELECT pc.state_machine_name FROM jetsapi.process_config pc
	          WHERE pc.process_name = pe.process_name) = 'reportsSM' THEN $2::integer
	    ELSE $1::integer END`

// pendingToSubmittedSQL records a pending run submitted once StartPendingTasks has started its
// state machine, if it is still pending. The execution runs from StartExecution on, so its
// status update can record the run before this statement: a sharding start that fails at
// once records it failed (claimIfUnrecorded, status_update.go). Until 2026-12-20 the write was
// unconditional, so such a run was written back to submitted, its failure details kept, and
// the sweep (timeOutSubmittedSQL) marked it timed_out once its time-out had passed. Now it
// keeps the status its update recorded.
const pendingToSubmittedSQL = `UPDATE jetsapi.pipeline_execution_status
	SET (status, last_update) = ('submitted', DEFAULT)
	WHERE key = $1 AND status = 'pending'`

func (ctx *DataTableContext) StartPendingTasks() (err error) {
	// Get a lock on stateMachineName
	// Get the tasks that are pending
	// Identify pending tasks ready to start
	// Update their status
	// Start their state machine / pipeline
	log.Println("StartPendingTasks Called")
	// Identify timeout tasks. last_update moves to the time-out, as every other
	// status change moves it, so the run shows as recently changed on Pipeline
	// Status and its Duration runs to the time-out (TestStartPendingTasksTimesOut).
	res, err := ctx.Dbpool.Exec(context.Background(), timeOutSubmittedSQL, 60*cpipesTimeoutMin, 60*reportsTimeoutMin)
	if err != nil {
		log.Println("Warning: while updating timed out tasks from pipeline_execution_status:", err)
	}
	log.Println("Updated timed_out tasks:", res)

	// Check if we have any pending tasks
	var pendCount sql.NullInt64
	err = ctx.Dbpool.QueryRow(context.Background(),
		`SELECT COUNT(*) 
    FROM jetsapi.pipeline_execution_status pe, jetsapi.process_config pc
    WHERE pe.status = $1 
      AND pe.process_name = pc.process_name`, "pending").Scan(&pendCount)
	if err != nil {
		err = fmt.Errorf("while getting count of pending tasks: %v", err)
		return
	}
	log.Println("Number of pending tasks:", pendCount.Int64)
	if pendCount.Int64 == 0 {
		// No pending task, nothig to do
		log.Println("StartPendingTasks: No pending tasks found")
		return
	}
	// Dev mode starts no state machine (startStateMachine), so it leaves the
	// pending tasks as they are rather than failing them: a workstation may be
	// reading a deployment's database, whose pending tasks are the deployment's
	// to start.
	if ctx.DevMode {
		log.Printf("StartPendingTasks: dev mode starts no state machine; %d pending task(s) left pending", pendCount.Int64)
		return
	}

	// The pipeline hold (jets/pipelinehold): every pending task stays pending
	// until it is released. The timed-out update above still runs.
	if pipelineHeld(context.Background()) {
		log.Printf("StartPendingTasks: pipeline starts are on hold; %d pending task(s) left pending", pendCount.Int64)
		return
	}

	// Lock the state machine tasks
	var lockToken string
	lockToken, err = ctx.lockStateMachine("0")
	if err != nil {
		return
	}
	defer ctx.unlockStateMachine(lockToken)

	// Get the count of running pipelines and the size of their main input file
	var submittedPipelinesCount, submittedTier1Count int64
	submittedPipelinesCount, submittedTier1Count, err = ctx.GetTaskThrottlingInfo("submitted")
	if err != nil {
		err = fmt.Errorf("while getting the count of running pipelines and the size of their main input file: %v", err)
		return
	}
	// Get the pending task info
	stmt := `
    SELECT 
      pe.key, pe.main_input_registry_key, pe.main_input_file_key, pe.client, 
      pe.process_name, pe.session_id, pe.status, pe.user_email,
      fk.file_size, pc.state_machine_name
    FROM jetsapi.pipeline_execution_status pe, jetsapi.file_key_staging fk, jetsapi.process_config pc
    WHERE pe.main_input_file_key = fk.file_key
      AND pe.status = $1
      AND pe.process_name = pc.process_name
    ORDER BY pe.last_update ASC;`

	// Get the pending tasks info
	rows, err := ctx.Dbpool.Query(context.Background(), stmt, "pending")
	if err != nil {
		err = fmt.Errorf("while getting pending tasks info: %v", err)
	}
	defer rows.Close()
	// Start pending tasks that qualifies
	var doThrottling bool
	for rows.Next() {
		var task PendingTask
		if err = rows.Scan(&task.Key, &task.MainInputRegistryKey, &task.MainInputFileKey, &task.Client,
			&task.ProcessName, &task.SessionId, &task.Status, &task.UserEmail, &task.FileSize, &task.StateMachineName); err != nil {
			return
		}
		// Submit task that qualify
		submittedPipelinesCount += 1
		size := int(task.FileSize.Int64 / 1024 / 1024 / 1024)
		if throttlingConfig.Size > 0 && size >= throttlingConfig.Size {
			submittedTier1Count += 1
		}
		doThrottling, err = EvalThrotting(submittedPipelinesCount, submittedTier1Count)
		if doThrottling || err != nil {
			// Do throttling or there is an error, don't submit more tasks
			return
		}
		// Start the state machine
		err = ctx.startStateMachine(&task)
		if err != nil {
			// Record the run failed, if it is still pending: a run its execution's
			// status update recorded meanwhile keeps its status (pendingToFailedSQL,
			// pending_tasks_failed_start.go)
			if err2 := ctx.recordFailedStart(task.Key, err); err2 != nil {
				return fmt.Errorf("failed to update pipeline status for failed start: %v (the start failed: %v)", err2, err)
			}
			continue
		}
		// Update the status of the task to submitted, if it is still pending
		// (pendingToSubmittedSQL)
		var tag pgconn.CommandTag
		tag, err = ctx.Dbpool.Exec(context.Background(), pendingToSubmittedSQL, task.Key)
		if err != nil {
			return fmt.Errorf("failed to update pipeline status: %v", err)
		}
		if tag.RowsAffected() == 0 {
			log.Printf("StartPendingTasks: the run with pipeline_execution_status key %d was recorded "+
				"while its state machine started, it keeps its status", task.Key)
		}
	}
	return rows.Err()
}

// staleLockAfter is the age past which the state machine lock is taken over.
// Every holder keeps the lock for a few statements and a few state machine
// starts, so a lock this old belongs to a process that died holding it: a
// lambda that timed out, or a task that was stopped. Before it was taken over,
// such a lock stayed until the session purge removed it, and every pipeline
// start waited about 17 minutes for it and failed.
const staleLockAfter = 5 * time.Minute

// tryLockStateMachine takes the lock named name for sessionId under token when it
// is free or older than staleAfter, in one statement. It reports whether the lock
// was taken, and whether it was taken over from a holder that left it.
func tryLockStateMachine(ctx context.Context, db *pgxpool.Pool, name, sessionId, token string,
	staleAfter time.Duration) (acquired, tookOver bool, err error) {

	stmt := `INSERT INTO jetsapi.pipeline_lock (state_machine_name, session_id, locked_at, lock_token)
		VALUES ($1, $2, now(), $3)
		ON CONFLICT (state_machine_name) DO UPDATE
			SET session_id = EXCLUDED.session_id, locked_at = now(), lock_token = EXCLUDED.lock_token
			WHERE pipeline_lock.locked_at < now() - make_interval(secs => $4)
		RETURNING xmax <> 0`
	err = db.QueryRow(ctx, stmt, name, sessionId, token, staleAfter.Seconds()).Scan(&tookOver)
	switch {
	case err == nil:
		return true, tookOver, nil
	case errors.Is(err, pgx.ErrNoRows):
		return false, false, nil
	default:
		return false, false, err
	}
}

// lockStateMachine takes the state machine lock, retrying with a doubling wait
// for about 17 minutes, and returns the token unlockStateMachine needs.
func (ctx *DataTableContext) lockStateMachine(sessionId string) (string, error) {
	stateMachineName := "all" // all or nothing - not per state machine anymore
	token := uuid.NewString()
	var t time.Duration = 1 * time.Second
	var err error
	for retry := 0; ; retry++ {
		var acquired, tookOver bool
		acquired, tookOver, err = tryLockStateMachine(context.Background(), ctx.Dbpool,
			stateMachineName, sessionId, token, staleLockAfter)
		if acquired {
			if tookOver {
				log.Printf("WARNING session %s took over the pipeline lock '%s', held for more than %v by a process that did not release it",
					sessionId, stateMachineName, staleLockAfter)
			}
			return token, nil
		}
		if retry >= 10 {
			break
		}
		time.Sleep(t)
		t *= 2
	}
	if err == nil {
		err = errors.New("the lock is held")
	}
	return "", fmt.Errorf("failed to lock the pipeline %s: %v", stateMachineName, err)
}

// unlockStateMachine releases the lock if it still holds token: a lock taken over
// since, from a holder slower than staleLockAfter, is the new holder's.
func (ctx *DataTableContext) unlockStateMachine(token string) {
	stateMachineName := "all" // all or nothing - not per state machine anymore
	stmt := "DELETE FROM jetsapi.pipeline_lock WHERE state_machine_name = $1 AND lock_token = $2"
	res, err := ctx.Dbpool.Exec(context.Background(), stmt, stateMachineName, token)
	switch {
	case err != nil:
		log.Printf("failed to unlock pipeline '%s': %v", stateMachineName, err)
	case res.RowsAffected() == 0:
		log.Printf("WARNING pipeline lock '%s' was not released: it had been taken over after %v", stateMachineName, staleLockAfter)
	}
}

// Returns [true] if throttling is required for [fileKey]
func (ctx *DataTableContext) checkThrottling(fileKey string) (bool, error) {
	// Get the fileKey size from file_key_staging table
	var fileSize sql.NullInt64
	stmt := "SELECT file_size FROM jetsapi.file_key_staging WHERE file_key = $1"
	err := ctx.Dbpool.QueryRow(context.Background(), stmt, fileKey).Scan(&fileSize)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// hum this is usually due to jetstore home path have changed, exit silently
			return false, nil
		}
		err = fmt.Errorf("while getting file_size from file_key_staging WHERE file_key = '%s': %v", fileKey, err)
		return false, err
	}

	// Get the count of running pipelines and the size of their main input file
	var submittedPipelinesCount, submittedTier1Count int64
	submittedPipelinesCount, submittedTier1Count, err = ctx.GetTaskThrottlingInfo("submitted")
	if err != nil {
		return false, err
	}
	submittedPipelinesCount += 1
	size := int(fileSize.Int64 / 1024 / 1024 / 1024)
	if throttlingConfig.Size > 0 && size >= throttlingConfig.Size {
		submittedTier1Count += 1
	}
	return EvalThrotting(submittedPipelinesCount, submittedTier1Count)
}

func EvalThrotting(submittedPipelinesCount, submittedTier1Count int64) (bool, error) {
	switch {
	case submittedPipelinesCount > int64(throttlingConfig.MaxConcurrentPipelines):
		// Put the current task into pending
		return true, nil
	case throttlingConfig.MaxPipeline > 0 && submittedTier1Count > int64(throttlingConfig.MaxPipeline):
		// Put the current task into pending
		return true, nil
	default:
		// Submit current task, no throttling
		return false, nil
	}
}

func (ctx *DataTableContext) GetTaskThrottlingInfo(taskStatus string) (int64, int64, error) {
	var err error
	stmt := `
    SELECT 
      COUNT(pe.key) AS pipeline_cnt, 
      SUM(CASE WHEN fk.file_size/1024/1024/1024 >= $1 THEN 1 ELSE 0 END) AS t1_cnt
    FROM jetsapi.pipeline_execution_status pe, jetsapi.process_config pc, jetsapi.file_key_staging fk
    WHERE pe.main_input_file_key = fk.file_key
      AND pe.status = $2
      AND pe.process_name = pc.process_name;`

	// Get the running tasks count
	var pipelineCount, t1Count sql.NullInt64
	err = ctx.Dbpool.QueryRow(context.Background(),
		stmt, throttlingConfig.Size, taskStatus).Scan(&pipelineCount, &t1Count)
	if err != nil {
		err = fmt.Errorf("while getting submitted tasks info with status '%s': %v", taskStatus, err)
	}
	//
	log.Printf("GetTaskThrottlingInfo: status %s, count %d, t1: %d\n", taskStatus, pipelineCount.Int64, t1Count.Int64)
	return pipelineCount.Int64, t1Count.Int64, err
}

// stateMachines are the state machines startStateMachine starts, and so the
// values process_config.state_machine_name may take.
var stateMachines = []string{"cpipesSM", "cpipesNativeSM", "reportsSM"}

// removedStateMachines were removed in release 3.1.0, and a process row of an
// older workspace may still name one.
var removedStateMachines = []string{"serverSM", "serverv2SM", "loaderSM"}

// checkStateMachineName refuses a state machine name that is not one of
// stateMachines, naming the process and the value.
func checkStateMachineName(processName, stateMachineName string) error {
	if slices.Contains(stateMachines, stateMachineName) {
		return nil
	}
	why := "JetStore has no such state machine"
	if slices.Contains(removedStateMachines, stateMachineName) {
		why = "that state machine was removed in release 3.1.0"
	}
	return fmt.Errorf("error: process %q has state_machine_name %q in process_config, and %s; "+
		"the pipeline is not started (state_machine_name must be one of %s)",
		processName, stateMachineName, why, strings.Join(stateMachines, ", "))
}

// devModeCodes are what a workstation run (runPipelineLocally) does for a
// process, and so the values process_config.devmode_code may take there: run
// the pipeline, run it and then its reports, or run the reports only.
var devModeCodes = []string{"run_cpipes_only", "run_cpipes_reports", "run_reports_only"}

// removedDevModeCodes ran the server path, removed in release 3.1.0 with its
// state machines; a process row of an older workspace may still hold one, or
// have taken run_server_reports, the column's default until 2026-11-29.
var removedDevModeCodes = []string{"run_server_only", "run_server_reports"}

// checkDevModeCode refuses a devmode code that is not one of devModeCodes,
// naming the process and the value. Only a workstation reads the code; a
// deployment starts the process's state machine whatever it holds.
func checkDevModeCode(processName, devModeCode string) error {
	if slices.Contains(devModeCodes, devModeCode) {
		return nil
	}
	why := "a workstation run has no such code"
	if slices.Contains(removedDevModeCodes, devModeCode) {
		why = "that code ran the server path, removed in release 3.1.0"
	}
	return fmt.Errorf("error: process %q has devmode_code %q in process_config, and %s; "+
		"the pipeline is not run (devmode_code must be one of %s)",
		processName, devModeCode, why, strings.Join(devModeCodes, ", "))
}

func (ctx *DataTableContext) startPipeline(devModeCode string, task *PendingTask, results *map[string]any) error {
	if ctx.DevMode {
		return ctx.runPipelineLocally(devModeCode, task, results)
	}
	return ctx.startStateMachine(task)
}

// errDevModeNoStateMachine is startStateMachine's refusal in dev mode.
var errDevModeNoStateMachine = errors.New("error: dev mode starts no state machine; run the pipeline from the Start Pipeline dialog, which runs it locally")

// startExecution starts a state machine; a variable so that a test can see
// whether it is called.
var startExecution = awsi.StartExecution

// pipelineHeld reports whether pipeline starts are on hold; a variable so that
// a test can hold them without Systems Manager.
var pipelineHeld = pipelinehold.IsHeld

// startStateMachine starts the task's state machine. **Never in dev mode**: a
// workstation has no state machine of its own, and one with AWS credentials
// would start a deployment's. Dev mode runs a pipeline locally instead
// (startPipeline, runPipelineLocally), and StartPendingTasks leaves pending
// tasks pending; this refusal keeps any other caller from reaching AWS.
func (ctx *DataTableContext) startStateMachine(task *PendingTask) error {
	var err error
	var name string

	if ctx.DevMode {
		return errDevModeNoStateMachine
	}

	// Guard against option-style argument injection before building command args.
	if err = task.validateForCommand(); err != nil {
		log.Printf("while validating task for startStateMachine: %v", err)
		return errors.New("error: invalid task argument")
	}

	peKey := strconv.Itoa(int(task.Key))

	runReportsCommand := []string{
		"-client", task.Client,
		"-processName", task.ProcessName,
		"-sessionId", task.SessionId,
		"-filePath", strings.Replace(task.MainInputFileKey.String, os.Getenv("JETS_s3_INPUT_PREFIX"), os.Getenv("JETS_s3_OUTPUT_PREFIX"), 1),
	}

	// Invoke states to execute a pipeline
	var processArn string
	var smInput map[string]any
	switch task.StateMachineName {
	case "cpipesSM", "cpipesNativeSM":
		// State Machine input for new cpipesSM all-in-one
		// Set NotifyApiGatewayOverride to "no_notifications", since we don't have the cpipesEnv when
		// calling start Sharding, api notification will be done in by sharding task
		// as needed.
		smInput = map[string]any{
			"startSharding": map[string]any{
				"pipeline_execution_key": task.Key,
				"file_key":               task.MainInputFileKey.String,
				"session_id":             task.SessionId,
			},
			"errorUpdate": map[string]any{
				"-peKey":                      peKey, // string for this one! - legacy alert!
				"-status":                     "failed",
				"file_key":                    task.MainInputFileKey.String,
				"cpipesMode":                  true,
				"notify_api_gateway_override": "no_notifications",
				"failureDetails":              "",
			},
		}
		if task.StateMachineName == "cpipesNativeSM" {
			processArn = os.Getenv("JETS_CPIPES_NATIVE_SM_ARN")
		} else {
			processArn = os.Getenv("JETS_CPIPES_SM_ARN")
		}

	case "reportsSM":
		processArn = os.Getenv("JETS_REPORTS_SM_ARN")
		smInput = map[string]any{
			"reportsCommand": runReportsCommand,
			"successUpdate": map[string]any{
				"-peKey":         peKey,
				"-status":        "completed",
				"file_key":       task.MainInputFileKey.String,
				"failureDetails": "",
			},
			"errorUpdate": map[string]any{
				"-peKey":         peKey,
				"-status":        "failed",
				"file_key":       task.MainInputFileKey.String,
				"failureDetails": "",
			},
		}
	default:
		// A pending task's process row may have changed since the run was queued.
		err = checkStateMachineName(task.ProcessName, task.StateMachineName)
		if err == nil {
			err = fmt.Errorf("error: state machine %q of process %q has no start", task.StateMachineName, task.ProcessName)
		}
		log.Println(err)
		return err
	}

	// StartExecution execute rule
	log.Printf("calling StartExecution on processArn: %s", processArn)
	log.Printf("calling StartExecution with: %v", smInput)
	name, err = startExecution(processArn, smInput, task.SessionId)
	if err != nil {
		log.Printf("while calling StartExecution on processUrn '%s': %v", processArn, err)
		err = errors.New("error while calling StartExecution")
		return err
	}
	log.Println("State Machine", name, "started")
	return nil
}

func (ctx *DataTableContext) runPipelineLocally(devModeCode string, task *PendingTask, results *map[string]any) error {

	var err error

	// The start refuses any other code before the run is written
	// (InsertPipelineExecutionStatus); this keeps another caller from marking a
	// run completed having run nothing.
	if err = checkDevModeCode(task.ProcessName, devModeCode); err != nil {
		log.Println(err)
		return err
	}

	// Guard against option-style argument injection before building command args.
	if err = task.validateForCommand(); err != nil {
		log.Printf("while validating task for runPipelineLocally: %v", err)
		return errors.New("error: invalid task argument")
	}

	workspaceName := os.Getenv("WORKSPACE")
	peKey := strconv.Itoa(int(task.Key))

	runReportsCommand := []string{
		"-client", task.Client,
		"-processName", task.ProcessName,
		"-sessionId", task.SessionId,
		"-filePath", strings.Replace(task.MainInputFileKey.String, os.Getenv("JETS_s3_INPUT_PREFIX"), os.Getenv("JETS_s3_OUTPUT_PREFIX"), 1),
	}

	var buf strings.Builder
	ca := StatusUpdate{
		Status:         "completed",
		Dbpool:         ctx.Dbpool,
		UsingSshTunnel: ctx.UsingSshTunnel,
		PeKey:          int(task.Key),
		FileKey:        task.MainInputFileKey.String,
		CpipesMode:     true,
		CpipesEnv:      ctx.CpipesEnv,
	}
	if devModeCode == "run_cpipes_only" || devModeCode == "run_cpipes_reports" {
		// The pipeline, all its steps in succession, by the local test driver
		cpipesArgs := []string{
			"-pipeline_execution_key", peKey,
			"-file_key", task.MainInputFileKey.String,
			"-session_id", task.SessionId,
		}
		// Sanitize the arguments to prevent injection of options/flags
		cpipesArgs = utils.SanitizeArgs(cpipesArgs)
		log.Printf("Run local cpipes driver: %s", cpipesArgs)
		lable := "CPIPES"
		cmd := exec.Command(utils.JetsBinPath("local_test_driver"), cpipesArgs...)
		cmd.Env = append(os.Environ(),
			fmt.Sprintf("WORKSPACE=%s", workspaceName),
			"JETSTORE_DEV_MODE=1", "USING_SSH_TUNNEL=1",
		)
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		log.Printf("Executing cpipes command '%v'", cpipesArgs)
		err = cmd.Run()
		(*results)["log"] = buf.String()
		if err != nil {
			log.Printf("while executing the local cpipes driver: %v", err)
			log.Println("=*=*=*=*=*=*=*=*=*=*=*=*=*=*")
			log.Printf("%s CAPTURED OUTPUT BEGIN", lable)
			log.Println("=*=*=*=*=*=*=*=*=*=*=*=*=*=*")
			log.Println((*results)["log"])
			log.Println("=*=*=*=*=*=*=*=*=*=*=*=*=*=*")
			log.Printf("%s CAPTURED OUTPUT END", lable)
			log.Println("=*=*=*=*=*=*=*=*=*=*=*=*=*=*")
			err = errors.New("error while running command")
			ca.Status = "failed"
			ca.FailureDetails = "Error while running command in test mode"
			// Update pipeline execution status table
			ca.ValidateArguments()
			ca.CoordinateWork()
			return err
		}
	}

	if devModeCode == "run_reports_only" || devModeCode == "run_cpipes_reports" {
		// Call run_report synchronously
		if ctx.UsingSshTunnel {
			runReportsCommand = append(runReportsCommand, "-usingSshTunnel")
		}
		// Sanitize the arguments to prevent injection of options/flags
		runReportsCommand = utils.SanitizeArgs(runReportsCommand)
		cmd := exec.Command(utils.JetsBinPath("run_reports"), runReportsCommand...)
		cmd.Env = append(os.Environ(),
			fmt.Sprintf("WORKSPACE=%s", workspaceName),
			"JETSTORE_DEV_MODE=1",
		)
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		log.Printf("Executing run_reports command '%v'", runReportsCommand)
		err = cmd.Run()
		(*results)["log"] = buf.String()
		if err != nil {
			log.Printf("while executing run_reports command '%v': %v", runReportsCommand, err)
			log.Println("=*=*=*=*=*=*=*=*=*=*=*=*=*=*")
			log.Println("CPIPES & REPORTS CAPTURED OUTPUT BEGIN")
			log.Println("=*=*=*=*=*=*=*=*=*=*=*=*=*=*")
			log.Println((*results)["log"])
			log.Println("=*=*=*=*=*=*=*=*=*=*=*=*=*=*")
			log.Println("CPIPES & REPORTS CAPTURED OUTPUT END")
			log.Println("=*=*=*=*=*=*=*=*=*=*=*=*=*=*")
			err = errors.New("error while running run_reports command")
			ca.Status = "failed"
			ca.FailureDetails = fmt.Sprintf("Error while running reports command in test mode: %s", (*results)["log"])
			// Update pipeline execution status table
			ca.ValidateArguments()
			ca.CoordinateWork()
			return err
		}
	}
	log.Println("============================")
	log.Println("CPIPES & REPORTS CAPTURED OUTPUT BEGIN")
	log.Println("============================")
	log.Println((*results)["log"])
	log.Println("============================")
	log.Println("CPIPES & REPORTS CAPTURED OUTPUT END")
	log.Println("============================")
	// all good, update server execution status table
	ca.ValidateArguments()
	ca.CoordinateWork()
	return err
}

func (ctx *DataTableContext) startLoader(dataTableAction *DataTableAction, irow int,
	inputLoaderStatusKey int, token string) (httpStatus int, err error) {
	httpStatus = http.StatusOK

	// Run the loader
	// extract the columns we need for the loader
	row := dataTableAction.Data[irow]
	objType := row["object_type"]
	client := row["client"]
	clientOrg := row["org"]
	tableName := row["table_name"]
	fileKey := row["file_key"]
	inputRegistrySessionId := row["input_registry.session_id"] // Session id used to register the file in input_registry table
	originSessionId := row["session_id"]                       // Loader session id is the origin session id
	userEmail := row["user_email"]
	if objType == nil || client == nil || fileKey == nil || inputRegistrySessionId == nil ||
		originSessionId == nil || userEmail == nil {
		log.Printf("error while preparing to run loader: unexpected nil among: objType: %v,"+
			" client: %v, fileKey: %v, inputRegistrySessionId: %v, originSessionId: %v, userEmail %v",
			objType, client, fileKey, inputRegistrySessionId, originSessionId, userEmail)
		httpStatus = http.StatusInternalServerError
		err = errors.New("error while running loader command")
		return
	}

	// Get the file info for the file to load from input_registry table
	// originDomainKeys is needed to register the loaded file in input_registry table after the load
	// is successful.
	var sourcePeriodKey sql.NullInt64
	var year, month, day int
	var inputFormat string
	var originDomainKeys []string
	var originSchemaProviderJson string
	var icJson, icPosCsv, inputFormatDataJson, scSchemaProviderJson sql.NullString
	// The file's live registration: a file whose session was deleted (its
	// registration marked) is not loaded.
	live, err := inputregistry.LiveRelation(context.Background(), ctx.Dbpool)
	if err != nil {
		log.Printf("While getting the live input_registry relation: %v", err)
		httpStatus = http.StatusInternalServerError
		err = errors.New("error while reading from input_registry table")
		return
	}
	stmt := `
		SELECT sp.key, year, month, day, sc.input_format, sc.domain_keys, ir.schema_provider_json,
					sc.input_columns_json, sc.input_columns_positions_csv, sc.input_format_data_json, sc.schema_provider_json
		FROM  ` + live + ` ir, jetsapi.source_period sp, jetsapi.source_config sc
		WHERE ir.file_key = $1 
		  AND ir.session_id = $2
			AND sp.key = ir.source_period_key
			AND ir.table_name = sc.table_name`
	err = ctx.Dbpool.QueryRow(context.Background(), stmt, fileKey, inputRegistrySessionId).Scan(
		&sourcePeriodKey, &year, &month, &day, &inputFormat, &originDomainKeys, &originSchemaProviderJson,
		&icJson, &icPosCsv, &inputFormatDataJson, &scSchemaProviderJson)
	if err != nil {
		log.Printf("While getting file info for file_key '%s' and session_id '%s': %v", fileKey, inputRegistrySessionId, err)
		httpStatus = http.StatusInternalServerError
		err = errors.New("error while reading from input_registry table")
		return
	}

	if !sourcePeriodKey.Valid {
		log.Printf("error: got nil key from input_registry key for file_key '%s' and session_id '%s'", fileKey, inputRegistrySessionId)
		httpStatus = http.StatusInternalServerError
		err = errors.New("error while reading from input_registry table")
		return
	}

	// Start the Jet_Loader pipeline, running pipeline as Any client and object_type
	// Make the schema provider to start the Jet_Loader pipeline
	cpipesEnv := map[string]any{
		"$CLIENT":                   client,
		"$ORG":                      clientOrg,
		"$OBJECT_TYPE":              objType,
		"${TABLE_NAME}":             tableName,
		"$ORIGIN_SESSIONID":         originSessionId,
		"$ORIGIN_DOMAIN_KEYS":       originDomainKeys,
		"$ORIGIN_SOURCE_PERIOD_KEY": int(sourcePeriodKey.Int64),
		"$INPUT_LOADER_STATUS_KEY":  inputLoaderStatusKey,
		"${STAGING_TABLE_NAME}":     tableName,
	}
	schemaInfo := &compute_pipes.SchemaProviderSpec{
		Key:                   "_main_input_",
		Type:                  "default",
		SourceType:            "main_input",
		Client:                "Any",
		ObjectType:            "Any",
		UseOriginSourceConfig: true,
		FileConfig: compute_pipes.FileConfig{
			FileKey:                 fileKey.(string),
			Format:                  inputFormat,
			DetectEncoding:          true,
			DetectCrAsEol:           true,
			Compression:             "none",
			UseLazyQuotes:           false,
			UseLazyQuotesSpecial:    true,
			VariableFieldsPerRecord: true,
			MultiColumnsInput:       true,
			EnforceRowMaxLength:     false,
			EnforceRowMinLength:     false,
			TrimColumns:             true,
			IsPartFiles:             false,
		},
		FileDate: fmt.Sprintf("%04d-%02d-%02d", year, month, day),
		Env:      cpipesEnv,
	}
	if icJson.Valid {
		// Convert the icJson string to []string
		// Used for headerless_csv or to read a subset of columns
		var ic []string
		err = json.Unmarshal([]byte(icJson.String), &ic)
		if err != nil {
			log.Printf("While unmarshalling input_columns_json: %v", err)
			httpStatus = http.StatusInternalServerError
			err = errors.New("error while preparing to start Jet_Loader pipeline")
			return
		}
		schemaInfo.Headers = ic
	}
	if icPosCsv.Valid {
		schemaInfo.FixedWidthColumnsCsv = icPosCsv.String
	}
	if inputFormatDataJson.Valid {
		schemaInfo.InputFormatDataJson = inputFormatDataJson.String
	}

	// Get file info from source_config.schema_provider_json if available, it will be overridden by the one in
	// input_registry.schema_provider_json if both are available, since input_registry is closer to the file
	// source and more likely to be updated with correct info.
	// Copy info from source_config schema provider
	if scSchemaProviderJson.Valid && len(scSchemaProviderJson.String) > 0 {
		// Unmarshal the schema_provider_json in source_config to get loading information
		err = json.Unmarshal([]byte(scSchemaProviderJson.String), schemaInfo)
		if err != nil {
			log.Printf("While unmarshalling source_config schema_provider_json: %v", err)
			httpStatus = http.StatusInternalServerError
			err = errors.New("error while preparing to start Jet_Loader pipeline")
			return
		}
	}
	// Copy info from input_registry schema provider
	if len(originSchemaProviderJson) > 0 {
		// Put the origin schema_provider_json into the cpipesEnv since we need it to register the loaded file
		cpipesEnv["$ORIGIN_SCHEMA_PROVIDER_JSON"] = originSchemaProviderJson

		// Unmarshal the origin schema_provider_json to get information for the loader pipeline
		err = json.Unmarshal([]byte(originSchemaProviderJson), schemaInfo)
		if err != nil {
			log.Printf("While unmarshalling origin schema_provider_json: %v", err)
			httpStatus = http.StatusInternalServerError
			err = errors.New("error while preparing to start Jet_Loader pipeline")
			return
		}
	}

	// In DevMode, set the cpipesEnv to DataTableContext for use by Jet_Loader process
	if ctx.DevMode {
		ctx.CpipesEnv = cpipesEnv
		log.Println("DevMode: Setting cpipes env to DataTableContext")
	}
	err = ctx.RegisterSchemaEvent(ctx.Dbpool, schemaInfo, token)
	if err != nil {
		log.Printf("While registering schema event to start Jet_Loader for input_loader_status key %d: %v", inputLoaderStatusKey, err)
		httpStatus = http.StatusInternalServerError
		err = errors.New("error while starting Jet_Loader pipeline")
		return
	}

	log.Printf("Started Jet_Loader pipeline for input_loader_status key %d", inputLoaderStatusKey)
	return
}

// API version to register schema event. This is used by the Jets_Loader process to avoid writing the event to s3 first.
// This is also used by the register key v2 lambda once the event is downloaded from s3.
func (ctx *DataTableContext) RegisterSchemaEvent(dbpool *pgxpool.Pool, schemaEvent *compute_pipes.SchemaProviderSpec, token string) error {

	// A nil event is an error rather than a panic. The
	// register-key lambda decodes a schema-event file holding a list into
	// []*SchemaProviderSpec, where a JSON null element is a nil pointer, and a
	// coordinator map's steps are the same type.
	if schemaEvent == nil {
		return errors.New("RegisterSchemaEvent: the schema event is null")
	}

	// Check if this is a pipeline_coordinator schema event
	if schemaEvent.Type == "pipeline_coordinator_map" {
		return ctx.ProcessCoordinatorMapRegisterSchemaEvent(dbpool, schemaEvent, token)
	}

	b, err := json.Marshal(schemaEvent)
	if err != nil {
		return fmt.Errorf("while marshalling schema info to json in RegisterSchemaEvent: %v", err)
	}

	schemaInfoJson := string(b)
	log.Printf("Registering schema event with schema info: %v", schemaInfoJson)
	var schemaInfo map[string]any
	err = json.Unmarshal(b, &schemaInfo)
	if err != nil {
		return fmt.Errorf("while unmarshalling schema info in RegisterSchemaEvent: %v", err)
	}

	// Prepare the register key request
	year, month, day := schemaEventDate(schemaEvent.FileDate, schemaEvent.FileKey)
	schemaInfo["year"] = year
	schemaInfo["month"] = month
	schemaInfo["day"] = day
	schemaInfo["schema_provider_json"] = schemaInfoJson

	// Check if the schema event has no request_id but has one in the env var section,
	// if so put it in the register key event so it gets put on the input_registry table for tracking the pipeline execution.
	if _, ok := schemaInfo["request_id"]; !ok {
		if env, ok := schemaInfo["env"].(map[string]any); ok {
			if reqId, ok := env["${REQUEST_ID}"].(string); ok && len(reqId) > 0 {
				schemaInfo["request_id"] = reqId
			}
		}
	}

	registerFileKeyAction := RegisterFileKeyAction{
		Action:        "register_keys",
		IsSchemaEvent: true,
		Data:          []map[string]any{schemaInfo},
	}
	result, _, err := ctx.RegisterFileKeys(&registerFileKeyAction, token)
	if err != nil {
		return err
	}
	// The event's one row must register input. RegisterFileKeys skips
	// such a row with a 200, by design for a request of many keys, so a schema
	// event for an unknown source config, or with no file_key, was reported as
	// handled when nothing would ever run.
	if n, _ := (*result)["registered"].(int); n == 0 {
		reason := "unknown reason"
		if skipped, _ := (*result)["skipped"].([]fileKeySkip); len(skipped) > 0 {
			reason = skipped[0].Reason
		}
		return fmt.Errorf("RegisterSchemaEvent: the schema event for client %v, vendor %v, object_type %v, file_key %v registered no input: %s",
			schemaInfo["client"], schemaInfo["vendor"], schemaInfo["object_type"], schemaInfo["file_key"], reason)
	}
	return nil
}

// schemaEventDate is the date a schema event registers under, its source period:
// its file_date; else, when that is absent or does not parse, the date its file
// key carries as year=, month= and day= (utils.FileKeyDate); else 1970-01-01. A
// file_date that does not parse is logged with its value, and so is a fallback to
// 1970 when the event gave a date in either place and neither could be read.
func schemaEventDate(fileDate, fileKey string) (year, month, day int) {
	if fileDate != "" {
		d, err := rdf.ParseDate(fileDate)
		if err == nil {
			return d.Year(), int(d.Month()), d.Day()
		}
		log.Printf("Schema event for file key %q has a file_date that does not parse, %q: %v; using the date of its file key",
			fileKey, fileDate, err)
	}
	if d, ok := utils.FileKeyDate(fileKey); ok {
		return d.Year(), int(d.Month()), d.Day()
	}
	if fileDate != "" || utils.FileKeyCarries(fileKey, "year") {
		log.Printf("Schema event for file key %q has no usable file_date and its file key carries no valid date; registering it under 1970-01-01",
			fileKey)
	}
	return 1970, 1, 1
}

// NewPipelineCoordinatorMapSchemaInfo creates the schema info for a pipeline coordinator map register schema event,
// which contains the coordinated pipes map and the post map event.
// coordinatedPipesMap is a list of schema_event_json
// postMapEvent is the schema event for the post map event, which will be called after all steps in the coordinated pipes map are executed.
// Returns the schema info for the pipeline coordinator map register schema event of type pipeline_coordinator_map, which can be passed to RegisterSchemaEvent.
func NewPipelineCoordinatorMapSchemaInfo(requestId string, coordinatedPipesJsonMap []*compute_pipes.SchemaProviderSpec,
	postMapEvent *compute_pipes.SchemaProviderSpec) (*compute_pipes.SchemaProviderSpec, error) {
	schemaInfo := &compute_pipes.SchemaProviderSpec{
		Type:                "pipeline_coordinator_map",
		CoordinatedPipesMap: coordinatedPipesJsonMap,
		PostMapEvent:        postMapEvent,
		RequestID:           requestId,
	}
	log.Printf("NewPipelineCoordinatorMapSchemaInfo called with RequestId=%s\n", requestId)
	return schemaInfo, nil
}

// ProcessCoordinatorMapRegisterSchemaEvent processes a pipeline coordinator map register schema event.
// Input schemaInfo is of Type "pipeline_coordinator_map" and contains the coordinated pipes map and the post map event:
//   - CoordinatedPipesMap: list of schema_event_json
//   - PostMapEvent: serialized SchemaProviderSpec
//   - RequestID: optional, if not exist, will be created and added to schemaInfo for tracking the pipeline execution
//
// This is called by RegisterSchemaEvent when the schema event is of type "pipeline_coordinator_map".
// and RegisterSchemaEvent is called for each step in the coordinated pipes map.
func (ctx *DataTableContext) ProcessCoordinatorMapRegisterSchemaEvent(dbpool *pgxpool.Pool,
	schemaInfo *compute_pipes.SchemaProviderSpec, token string) error {

	// Setup a Process Coordinator pipeline
	log.Printf("Processing pipeline coordinator map register schema event with schema info: %v", schemaInfo)

	coordinatedPipesMap := schemaInfo.CoordinatedPipesMap
	if len(coordinatedPipesMap) == 0 {
		return fmt.Errorf("coordinated_pipes_json_map is missing or not a list of schemaInfo")
	}
	var postMapEventJson string
	if schemaInfo.PostMapEvent != nil {
		postMapEventJsonBytes, err := json.Marshal(schemaInfo.PostMapEvent)
		if err != nil {
			return fmt.Errorf("while marshalling post map event schema: %v", err)
		}
		postMapEventJson = string(postMapEventJsonBytes)
	}
	// Insert into table jetsapi.pipeline_coordinator_map
	// Check if schemaInfo already contains a "request_id", if not create one.
	requestId := schemaInfo.RequestID
	if requestId == "" {
		//TODO set request_id in schema providers and env var accordingly
		// Set to schema providers & env var of the map, and to env var (only) to post map event.
		// requestId = uuid.New().String()
		// schemaInfo["request_id"] = requestId
		return fmt.Errorf("request_id is missing in schemaInfo, it must be provided for pipeline coordinator map register schema event")
	}
	// Check every step before writing anything: a step that cannot
	// register left the map in_progress for ever, with the steps before it
	// running.
	for i, step := range coordinatedPipesMap {
		if err := ctx.checkCoordinatedStep(step); err != nil {
			return fmt.Errorf("coordinator map %s: step %d: %v", requestId, i+1, err)
		}
	}
	// The map is 'registering' until every step is registered, so that its post
	// map pipeline does not start while a step is still to register, however
	// fast the runs of the steps before it finish (startPostMapWhenDone). The
	// schema's default for status is 'registering' since release 4.1.25; it was
	// 'in-progress', which nothing writes, and update_db leaves an existing
	// column's default as it is, so every writer names the status.
	stmt := `INSERT INTO jetsapi.pipeline_coordinator_map (request_id, status, nbr_tasks, schema_provider_json) VALUES ($1, 'registering', 0, $2)`
	_, err := dbpool.Exec(context.Background(), stmt, requestId, postMapEventJson)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" { // unique_violation, on request_id
			return requestIdInUseError(dbpool, requestId)
		}
		return fmt.Errorf("while inserting into pipeline_coordinator_map: %v", err)
	}

	// For each step in coordinatedPipesMap, unmarshal the schema_event_json and call RegisterSchemaEvent
	for i, step := range coordinatedPipesMap {
		err = ctx.RegisterSchemaEvent(dbpool, step, token)
		if err != nil {
			err = fmt.Errorf("coordinator map %s: step %d of %d failed to register: %v", requestId, i+1, len(coordinatedPipesMap), err)
			log.Println(err)
			// Fail the map and announce it once, as a failed task of the map
			// does; the steps before this one are already running.
			notice := &StatusUpdate{
				Dbpool:                   dbpool,
				SessionId:                fmt.Sprintf("register_step_%d", i+1),
				Status:                   "failed",
				FileKey:                  step.FileKey,
				FailureDetails:           err.Error(),
				CpipesEnv:                step.Env,
				NotifyApiGatewayOverride: step.NotifyApiGatewayOverride,
			}
			failed := &SchemaProviderShort{
				NotifyApiGatewayOverride:         step.NotifyApiGatewayOverride,
				RequestID:                        requestId,
				NotificationTemplatesOverrides:   step.NotificationTemplatesOverrides,
				NotificationRoutingOverridesJson: step.NotificationRoutingOverridesJson,
			}
			if ferr := failPipelineCoordinatorMap(dbpool, requestId, notice.SessionId,
				postMapEventJson, failed, notice, false); ferr != nil {
				log.Printf("while failing coordinator map %s: %v", requestId, ferr)
			}
			return err
		}
	}

	// Every step is registered: record how many runs they started, open the map
	// to its runs, and start the post map pipeline if they have all finished
	// already, or if the steps started none. A map a run failed meanwhile is
	// failed and stays so.
	runs, err := mapRuns(dbpool, requestId)
	if err != nil {
		return err
	}
	_, err = dbpool.Exec(context.Background(),
		`UPDATE jetsapi.pipeline_coordinator_map SET status = 'in_progress', nbr_tasks = $2
		 WHERE request_id = $1 AND status = 'registering'`, requestId, len(runs))
	if err != nil {
		return fmt.Errorf("coordinator map %s: while opening it to its runs: %v", requestId, err)
	}
	log.Printf("coordinator map %s: %d steps registered, starting %d runs", requestId, len(coordinatedPipesMap), len(runs))
	return startPostMapWhenDone(dbpool, requestId, "")
}

// requestIdInUseError is the error of a coordinator map registered with the
// request id of a map whose row is still there: pipeline_coordinator_map is
// keyed on request_id, and the runs of a map are found by it, so one request id
// names one map. Its row stays while anything of the map is left (an item, a
// live registration naming the request id, a run pending or submitted), and a
// map nothing refers to any more stays until the session purge deletes it,
// RETENTION_DAYS after it was registered (sessionpurge, PurgeUnreferencedRequests).
// The error names the request id, the existing map's status and, when the
// schema has it, when it was registered.
func requestIdInUseError(dbpool *pgxpool.Pool, requestId string) error {
	var status string
	var createdAt *time.Time
	err := dbpool.QueryRow(context.Background(),
		`SELECT status, created_at FROM jetsapi.pipeline_coordinator_map WHERE request_id = $1`,
		requestId).Scan(&status, &createdAt)
	if err != nil {
		// A schema before release 4.1.26 has no created_at.
		err = dbpool.QueryRow(context.Background(),
			`SELECT status FROM jetsapi.pipeline_coordinator_map WHERE request_id = $1`, requestId).Scan(&status)
	}
	existing := "a coordinator map with this request_id is already registered"
	if err == nil {
		existing = fmt.Sprintf("a coordinator map with this request_id is already registered (status %s", status)
		if createdAt != nil {
			existing += ", registered " + createdAt.UTC().Format(time.RFC3339)
		}
		existing += ")"
	}
	return fmt.Errorf("coordinator map request_id %q cannot be used: %s. A request_id names one map: "+
		"its row is kept while a run, an item or a live registration of the map is left, and a map nothing "+
		"refers to any more is deleted by the session purge RETENTION_DAYS after it was registered. "+
		"Register the map with a new request_id", requestId, existing)
}

// checkCoordinatedStep is what a coordinator map's step needs to register, checked
// before the map is written: a step, a file_key, and a source_config for its
// client, vendor and object_type, resolved as RegisterFileKeys resolves them.
func (ctx *DataTableContext) checkCoordinatedStep(step *compute_pipes.SchemaProviderSpec) error {
	if step == nil {
		return errors.New("the step is null")
	}
	if len(step.FileKey) == 0 {
		return errors.New("the step has no file_key")
	}
	components := map[string]any{"client": step.Client, "vendor": step.Vendor, "object_type": step.ObjectType}
	ctx.updateFileKeyComponentCase(&components)
	var n int
	err := ctx.Dbpool.QueryRow(context.Background(),
		`SELECT count(*) FROM jetsapi.source_config WHERE client=$1 AND org=$2 AND object_type=$3`,
		components["client"], components["org"], components["object_type"]).Scan(&n)
	if err != nil {
		return fmt.Errorf("while reading source_config: %v", err)
	}
	if n == 0 {
		return fmt.Errorf("no source_config for client %q, vendor %q, object_type %q", step.Client, step.Vendor, step.ObjectType)
	}
	return nil
}
