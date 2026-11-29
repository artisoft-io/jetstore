// What a run whose node the kill switch stopped reports and registers.
//
// CoordinateWork's "interrupted" arm used to record "interrupted" in
// pipeline_execution_status and leave ca.Status holding what the state machine
// passed in, which on the success path is "completed". Every reader after the
// switch read ca.Status, so input_loader_status recorded an interrupted load as
// completed, the loader registered its file, and a pipeline registered its
// partial outputs as inputs for the next process.
//
// That arm is gone since release 4.1.26. A node the kill switch stops records
// "interrupted" and returns ErrKillSwitch, so its worker fails and the state
// machine passes "failed": the arm was reachable only from the success path,
// which no such run takes. A run with such a node is failed, and its failure
// details carry the node's error.
//
// The "recovered" arm, a worker that failed on the success path, went with it
// for the same reason: a failed worker returns its error, so the state machine
// passes "failed". A run with a failed worker is failed whichever path it
// takes.
//
// These tests drive a run through each status CoordinateWork computes and read
// back what each reader wrote. Needs JETS_TEST_DSN; skipped otherwise. Locally:
//
//	docker run -d --rm -e POSTGRES_PASSWORD=pw -p 5477:5432 postgres:16
//	JETS_TEST_DSN=postgres://postgres:pw@localhost:5477/postgres go test ./jets/datatable/ -run Interrupted
package datatable

import (
	"context"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/compute_pipes"
)

// statusCases are the two statuses CoordinateWork computes, each as the pair
// (what the state machine passed in, what the workers recorded), and want, the
// status recorded. The kill switch's two cases are the run the state machine
// reports failed, which is what happens, and the same run on the success path,
// which does not and is failed all the same; so is a worker that failed for
// another reason, on the success path. A worker recorded "errors" is completed:
// no worker writes it since release 3.1.0, and until release 4.1.26 such a run
// was recorded "errors".
var statusCases = []struct {
	name           string
	inStatus       string
	workerStatuses []string
	want           string
}{
	{"completed", "completed", []string{"completed", "completed"}, "completed"},
	{"failed worker on the success path", "completed", []string{"completed", "failed"}, "failed"},
	{"errors, which no worker writes", "completed", []string{"completed", "errors"}, "completed"},
	{"kill switch", "failed", []string{"completed", "interrupted"}, "failed"},
	{"kill switch on the success path", "completed", []string{"completed", "interrupted"}, "failed"},
	{"failed", "failed", []string{"failed"}, "failed"},
}

// caseId is a case's name as it goes into a session id or a request id.
func caseId(name string) string { return strings.ReplaceAll(name, " ", "-") }

// withNoManifestUpload stubs the run manifest's s3 upload, which a completed
// run makes and which is not what these tests are about.
func withNoManifestUpload(t *testing.T) {
	t.Helper()
	restore := compute_pipes.RunManifestUploader
	compute_pipes.RunManifestUploader = func(bucket, objKey string, buf []byte) error { return nil }
	t.Cleanup(func() { compute_pipes.RunManifestUploader = restore })
}

// TestAKillSwitchedLoadIsRecordedFailed covers the loader path, which records
// input_loader_status and registers the loaded file in input_registry.
func TestAKillSwitchedLoadIsRecordedFailed(t *testing.T) {
	pool := widenedTestPool(t, append(manifestRunTables, "input_loader_status")...)
	ctx := context.Background()
	withNoManifestUpload(t)

	// A failed load has always registered its file, and still does, the load
	// the kill switch stopped among them.
	wantRegistered := map[string]bool{
		"completed": true, "failed": true,
	}
	for _, c := range statusCases {
		t.Run(c.name, func(t *testing.T) {
			sessionId := "load-" + caseId(c.name)
			originSessionId := "origin-" + caseId(c.name)
			peKey := seedRun(t, pool, sessionId, c.workerStatuses)
			var ilKey int
			if err := pool.QueryRow(ctx, `INSERT INTO jetsapi.input_loader_status
				(object_type, table_name, client, file_key, source_period_key, session_id, status, user_email)
				VALUES ('claim', 'acme_claims', 'acme', 'in/claims.csv', 1, $1, 'submitted', 'x@y.z')
				RETURNING key`, sessionId).Scan(&ilKey); err != nil {
				t.Fatalf("input_loader_status: %v", err)
			}
			ca := &StatusUpdate{
				CpipesMode: true,
				CpipesEnv: map[string]any{
					"$INPUT_LOADER_STATUS_KEY":  ilKey,
					"$CLIENT":                   "acme",
					"$ORG":                      "",
					"$OBJECT_TYPE":              "claim",
					"$ORIGIN_SESSIONID":         originSessionId,
					"$ORIGIN_SOURCE_PERIOD_KEY": 1,
					"${STAGING_TABLE_NAME}":     "acme_claims",
					"$SESSIONID":                sessionId,
				},
				Dbpool:  pool,
				PeKey:   peKey,
				Status:  c.inStatus,
				FileKey: "in/claims.csv",
			}
			if err := ca.CoordinateWork(); err != nil {
				t.Fatalf("CoordinateWork: %v", err)
			}
			var loaderStatus string
			if err := pool.QueryRow(ctx,
				`SELECT status FROM jetsapi.input_loader_status WHERE key = $1`, ilKey).
				Scan(&loaderStatus); err != nil {
				t.Fatalf("reading input_loader_status: %v", err)
			}
			if loaderStatus != c.want {
				t.Errorf("input_loader_status recorded %q, want %q", loaderStatus, c.want)
			}
			var registered int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.input_registry
				WHERE session_id = $1 AND source_type = 'file'`, originSessionId).
				Scan(&registered); err != nil {
				t.Fatalf("reading input_registry: %v", err)
			}
			if (registered > 0) != wantRegistered[c.want] {
				t.Errorf("the %s load registered %d files, want registered = %v",
					c.name, registered, wantRegistered[c.want])
			}
		})
	}
}

// TestAKillSwitchedRunRegistersNoDbTable is the pipeline path's half: the
// ${REGISTER_DB_TABLE} registration, which shares its guard with the output
// tables' (outputsAreUsable).
func TestAKillSwitchedRunRegistersNoDbTable(t *testing.T) {
	pool := widenedTestPool(t, manifestRunTables...)
	ctx := context.Background()
	withNoManifestUpload(t)

	wantRegistered := map[string]bool{
		"completed": true, "failed": false,
	}
	for _, c := range statusCases {
		t.Run(c.name, func(t *testing.T) {
			sessionId := "dbt-" + caseId(c.name)
			peKey := seedRun(t, pool, sessionId, c.workerStatuses)
			ca := &StatusUpdate{
				CpipesMode: true,
				CpipesEnv: map[string]any{
					"${REGISTER_DB_TABLE}": 1,
					"$CLIENT":              "acme",
					"$ORG":                 "",
					"${DB_TABLE_OBJ_TYPE}": "claim",
					"$SESSIONID":           sessionId,
					"$YEAR":                2026,
					"$MONTH":               9,
					"$DAY":                 21,
					"${TABLE_NAME}":        "claims_report",
				},
				Dbpool:  pool,
				PeKey:   peKey,
				Status:  c.inStatus,
				FileKey: "in/claims.csv",
			}
			if err := ca.CoordinateWork(); err != nil {
				t.Fatalf("CoordinateWork: %v", err)
			}
			var registered int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.input_registry
				WHERE session_id = $1 AND source_type = 'db_table'`, sessionId).
				Scan(&registered); err != nil {
				t.Fatalf("reading input_registry: %v", err)
			}
			if (registered > 0) != wantRegistered[c.want] {
				t.Errorf("the %s run registered %d db tables, want registered = %v",
					c.name, registered, wantRegistered[c.want])
			}
		})
	}
}

// outputsAreUsable is total over the statuses CoordinateWork computes and
// refuses anything else, so a status added to its switch registers nothing
// until it is named here. "recovered", "interrupted" and "errors" are refused:
// the switch computes none of them since release 4.1.26.
func TestOutputsAreUsable(t *testing.T) {
	for status, want := range map[string]bool{
		"completed": true, "errors": false, "recovered": false,
		"interrupted": false, "failed": false, "": false, "submitted": false,
	} {
		if got := outputsAreUsable(status); got != want {
			t.Errorf("outputsAreUsable(%q) = %v, want %v", status, got, want)
		}
	}
}

// TestAKillSwitchedRunIsFailedAndSaysWhy: what pipeline_execution_status holds
// for a run whose node the kill switch stopped, as each worker reaches the
// status update. Until release 4.1.26 the status update read the error of a
// failed node only, so the run's failure did not say the kill switch stopped
// it; and a run on the success path was recorded interrupted with failure
// details, class and source that said nothing.
//
// The kill switch applies on a Lambda only, so a node it stopped ran on a
// Lambda, whose error the state machine has. An ECS task's stopped reason comes
// with a node that failed for another reason, and that node's own error leads
// it, which is the case beside them.
func TestAKillSwitchedRunIsFailedAndSaysWhy(t *testing.T) {
	pool := widenedTestPool(t, manifestRunTables...)
	ctx := context.Background()
	withNoManifestUpload(t)

	killSwitch := compute_pipes.ErrKillSwitch.Error()
	cases := []struct {
		name           string
		inStatus       string
		in             FailureInfo // what the state machine passed, decoded
		workerStatuses []string
		want           FailureInfo
	}{
		{
			// A Lambda's error is the node's: the state machine has its errorMessage.
			name:           "lambda",
			inStatus:       "failed",
			in:             FailureInfo{Details: killSwitch, Class: "errorString", Source: FailureSourceLambdaErrorMessage},
			workerStatuses: []string{"completed", "interrupted"},
			want: FailureInfo{Details: killSwitchNodeError, Class: "errorString",
				Source: FailureSourceNodeErrorMessage},
		},
		{
			// An ECS task that failed for another reason: the state machine has
			// only the task's stopped reason, and the node's own error leads it.
			name:     "ecs task that failed",
			inStatus: "failed",
			in: FailureInfo{Details: "Essential container in task exited", Class: "States.TaskFailed",
				Source: FailureSourceEcsStoppedReason},
			workerStatuses: []string{"completed", "failed"},
			want: FailureInfo{Details: "the failed node's error (Essential container in task exited)",
				Class: "States.TaskFailed", Source: FailureSourceNodeErrorMessage},
		},
		{
			// The success path, which no such run takes; decoded from the empty
			// string the success update passes.
			name:           "success path",
			inStatus:       "completed",
			in:             FailureInfo{Source: FailureSourcePlainString},
			workerStatuses: []string{"completed", "interrupted"},
			want:           FailureInfo{Details: killSwitchNodeError, Source: FailureSourceNodeErrorMessage},
		},
		{
			// A node of the same Lambda step that failed for another reason
			// comes first, ahead of the kill switch's error the state machine
			// had from the node it stopped.
			name:           "and a failed node",
			inStatus:       "failed",
			in:             FailureInfo{Details: killSwitch, Class: "errorString", Source: FailureSourceLambdaErrorMessage},
			workerStatuses: []string{"interrupted", "failed"},
			want: FailureInfo{Details: "the failed node's error (" + killSwitch + ")", Class: "errorString",
				Source: FailureSourceNodeErrorMessage},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sessionId := "ks-" + caseId(c.name)
			peKey := seedRun(t, pool, sessionId, c.workerStatuses)
			if _, err := pool.Exec(ctx, `UPDATE jetsapi.pipeline_execution_details
				SET error_message = 'the failed node''s error'
				WHERE pipeline_execution_status_key = $1 AND status = 'failed'`, peKey); err != nil {
				t.Fatalf("%v", err)
			}
			ca := &StatusUpdate{
				CpipesMode:     true,
				CpipesEnv:      map[string]any{},
				Dbpool:         pool,
				PeKey:          peKey,
				Status:         c.inStatus,
				FileKey:        "in/claims.csv",
				FailureDetails: c.in.Details,
				FailureClass:   c.in.Class,
				FailureSource:  c.in.Source,
			}
			if err := ca.CoordinateWork(); err != nil {
				t.Fatalf("CoordinateWork: %v", err)
			}
			var status string
			var got FailureInfo
			if err := pool.QueryRow(ctx, `SELECT status, failure_details, failure_class, failure_source
				FROM jetsapi.pipeline_execution_status WHERE key = $1`, peKey).
				Scan(&status, &got.Details, &got.Class, &got.Source); err != nil {
				t.Fatalf("reading the run: %v", err)
			}
			if status != "failed" {
				t.Errorf("the run was recorded %q, want failed", status)
			}
			if got != c.want {
				t.Errorf("the run's failure is %+v,\n want %+v", got, c.want)
			}
			// The run's step totals are recorded as for any cpipes run.
			var steps int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.cpipes_execution_status_details
				WHERE session_id = $1`, sessionId).Scan(&steps); err != nil {
				t.Fatalf("%v", err)
			}
			if steps != 1 {
				t.Errorf("the run has %d cpipes_execution_status_details row(s), want 1", steps)
			}
		})
	}
}
