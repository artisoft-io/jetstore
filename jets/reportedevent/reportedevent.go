// Package reportedevent records in jetsapi.reported_event what a JetStore
// component found wrong and would otherwise have said only in its log.
//
// Two kinds of event, told apart by their severity:
//
//   - an error: the step failed for it, but nothing else in the database
//     shows that, because the run's status was recorded before the step
//     failed. A status update whose output registration the database refused
//     is one: the run reads completed, and the failure is in the Step
//     Functions execution and the Lambda's log only.
//   - a warning: the component went on past it, because failing the pipeline
//     for it would be worse than the condition. A constraint the migration
//     added NOT VALID is one; a run manifest that was not written is another.
//
// A log line is read by whoever goes looking in the right log group at the
// right time; a row is read by the agent layer, by a query, and by anything
// that reports on a session. So a component that reports an event still logs
// it: the row is in addition to the log, not instead of it.
//
// Writing an event never fails the caller's step on its own: ReportOrLog logs
// a write that did not land (a database not yet migrated has no table) and
// goes on. The event_code is a stable name for what happened, declared below;
// a new kind of event adds a code rather than reusing one.
package reportedevent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"

	"github.com/jackc/pgx/v5/pgconn"
)

// The severities, as the table's CHECK constraint names them.
const (
	SeverityError   = "error"
	SeverityWarning = "warning"
)

// The sources: the component that reports the event.
const (
	SourceStatusUpdate = "status_update"
	SourceMigrateDb    = "migratedb"
	// The apiserver's background work: its hourly loop, the pipeline hold
	// watcher, the user deletions it runs after replying, the steps of its
	// start, and the workspace actions it finishes after replying.
	SourceApiServer = "apiserver"
	// The secret rotation Lambda (cdk/jetstore_one/lambdas/rotate_secret),
	// for the four secrets it rotates and every step of a rotation.
	SourceRotateSecret = "rotate_secret"
	// The update_db binary, for what it finds while loading JetStore's own
	// init script, jets_init_db.sql.
	SourceUpdateDb = "update_db"
)

// The event codes in use.
const (
	// An output of a run (a domain table of its process, or its db_table)
	// that input_registry refused, so the pipelines that read it did not
	// start. An error: the status update fails.
	OutputRegistrationFailed = "output_registration_failed"
	// The pipeline_coordinator_map of a run's request could not be updated,
	// so a pipeline waiting on the map may not start. An error: the status
	// update fails.
	PipelineCoordinatorUpdateFailed = "pipeline_coordinator_update_failed"
	// A completed run's manifest was not written, so nothing downstream can
	// tell it from a run that did not complete. A warning.
	RunManifestNotWritten = "run_manifest_not_written"
	// A run's main input count and span, shown on Pipeline Status, were not
	// written. A warning.
	RunInputSummaryNotWritten = "run_input_summary_not_written"
	// The pipelines waiting as pending could not be started by this status
	// update; the next one tries again. A warning.
	PendingTasksNotStarted = "pending_tasks_not_started"
	// A CHECK constraint of a system table that rows violate, so it is NOT
	// VALID: rows written since it was added are checked, those rows are
	// not. Reported by every migration until no row violates it. A warning.
	CheckConstraintNotValid = "check_constraint_not_valid"
	// A unique index of a system table that the migration did not create,
	// because rows hold the same value of it; details name the rows' values.
	// Reported by every migration until none does, and the migration that
	// finds none creates it. A warning.
	UniqueIndexNotCreated = "unique_index_not_created"
	// A platform client of jets_init_db.sql (Any, JetsA) that the script did
	// not insert, because a client of the installation holds its name in
	// another letter case and the unique index on lower(client) refuses a
	// second; details name both. Reported by every base init until the other
	// client is renamed or deleted, and that init inserts the platform
	// client. A warning.
	PlatformClientNotInserted = "platform_client_not_inserted"
	// The secrets rotated and an apiserver task did not reload them (the API
	// secret, the database connection, the restricted logins or the
	// encryption key). An error.
	SecretRotationFailed = "secret_rotation_failed"
	// A step of a secret's rotation failed in the rotation Lambda
	// (createSecret, setSecret, testSecret or finishSecret), so the secret was
	// not rotated; details name the secret's role and name, the step, the
	// version and, for the database secret's test, whether the password was
	// reverted. Secrets Manager tries the rotation again. An error. Not
	// secret_rotation_failed, which is the apiserver not reloading secrets that
	// did rotate.
	SecretRotationStepFailed = "secret_rotation_step_failed"
	// A run of the user deletions queued in session_deletion stopped before
	// it finished; the sessions it did not reach stay queued. An error.
	SessionDeletionsFailed = "session_deletions_failed"
	// A workspace action finished after its request was answered (a compile,
	// a client configuration load) and its status was not written to
	// workspace_registry, which still reads in progress. An error.
	WorkspaceStatusNotWritten = "workspace_status_not_written"
	// A step of the apiserver's start that it went on past, such as syncing
	// the workspace overrides from the database; details.step says which.
	// A warning.
	StartupStepFailed = "startup_step_failed"
	// A pipeline configuration that reads a process input of another client
	// (jets/crossclient), one event per input, reported at each apiserver
	// start until the row is corrected. Client is the pipeline's. A warning:
	// the apiserver starts, and the save and the load refuse new ones.
	PipelineReadsOtherClientInput = "pipeline_reads_other_client_input"
)

// Event is one row of jetsapi.reported_event. Client, SessionId and PeKey are
// left empty (0) where the event has no run; Client is read from the run's
// pipeline_execution_status row when it is empty and PeKey is not.
type Event struct {
	Severity  string
	Source    string
	Code      string
	Client    string
	SessionId string
	PeKey     int
	Message   string
	Details   map[string]any
}

// DB is what Report needs of a connection: a *pgxpool.Pool, a *pgx.Conn or a
// pgx.Tx.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

const insertSQL = `INSERT INTO jetsapi.reported_event
	(severity, source, event_code, client, session_id, pipeline_execution_status_key, message, details)
	VALUES ($1, $2, $3,
	  COALESCE(NULLIF($4, ''), (SELECT client FROM jetsapi.pipeline_execution_status WHERE key = $6::int)),
	  NULLIF($5, ''), NULLIF($6::int, 0), $7, $8)`

// Report writes e, and returns the error of a write that did not land.
func Report(ctx context.Context, db DB, e Event) error {
	if e.Severity != SeverityError && e.Severity != SeverityWarning {
		return fmt.Errorf("reported event %s: severity %q is neither %s nor %s", e.Code, e.Severity,
			SeverityError, SeverityWarning)
	}
	if e.Source == "" || e.Code == "" || e.Message == "" {
		return fmt.Errorf("reported event %q from %q: a source, a code and a message are required", e.Code, e.Source)
	}
	var details any
	if len(e.Details) > 0 {
		b, err := json.Marshal(e.Details)
		if err != nil {
			return fmt.Errorf("reported event %s: details: %w", e.Code, err)
		}
		details = string(b)
	}
	if _, err := db.Exec(ctx, insertSQL, e.Severity, e.Source, e.Code, e.Client, e.SessionId, e.PeKey,
		e.Message, details); err != nil {
		return fmt.Errorf("while writing reported event %s to jetsapi.reported_event: %w", e.Code, err)
	}
	return nil
}

// ReportOrLog writes e and logs a write that did not land, so that reporting
// an event never fails the step that reports it.
func ReportOrLog(ctx context.Context, db DB, e Event) {
	if err := Report(ctx, db, e); err != nil {
		log.Printf("%s %v (the event: %s)", e.SessionId, err, e.Message)
	}
}
