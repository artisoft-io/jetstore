// Locus run_error_reported: an error JetStore reported for a run it did not
// fail, read from jetsapi.reported_event.
//
// Needs JETS_TEST_DSN; run with -count=1.
package triage

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

var reportedTables = append(slices.Clone(migratedTables), "reported_event")

func reportEvent(t *testing.T, pool *pgxpool.Pool, session, severity, code, message string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO jetsapi.reported_event
		(severity, source, event_code, client, session_id, message)
		VALUES ($1, 'status_update', $2, 'client1', $3, $4)`, severity, code, session, message); err != nil {
		t.Fatalf("reporting %s for %s: %v", code, session, err)
	}
}

func classifyRun(t *testing.T, pool *pgxpool.Pool, session string) *Report {
	t.Helper()
	ev, err := Gather(context.Background(), pool, session, 0)
	if err != nil {
		t.Fatal(err)
	}
	r := Default().Classify(ev)
	assertAllValid(t, r)
	return r
}

// A completed run whose outputs were not registered is present at the locus,
// with its codes and first message in the basis; a run with only a warning, or
// with nothing reported, is absent; a job's row is not evaluable.
func TestRunErrorReported(t *testing.T) {
	pool := freshDB(t, "triage_run_error_reported", reportedTables)
	for _, s := range []string{"failed-registration", "warned", "clean"} {
		k := header(t, pool, "client1", "loader", "claims", s, "completed", now)
		workerRow(t, pool, k, "client1", "loader", s, ShardingStepId, 0, "completed", 10, 10, "", now)
	}
	reportEvent(t, pool, "failed-registration", "warning", "pending_tasks_not_started", "no tasks started")
	reportEvent(t, pool, "failed-registration", "error", "output_registration_failed",
		"while registering the outputs: duplicate key")
	reportEvent(t, pool, "failed-registration", "error", "output_registration_failed", "a second time")
	reportEvent(t, pool, "warned", "warning", "run_manifest_not_written", "no manifest")

	f := findingAt(classifyRun(t, pool, "failed-registration"), LocusRunErrorReported)
	if f.Verdict != Present {
		t.Fatalf("a run with two reported errors reads %s: %s", f.Verdict, f.Basis)
	}
	for _, want := range []string{"2 errors", `reads "completed"`, "output_registration_failed (2)",
		"while registering the outputs: duplicate key", "1 warning, which this locus does not read"} {
		if !strings.Contains(f.Basis, want) {
			t.Errorf("the basis does not say %q: %s", want, f.Basis)
		}
	}
	if len(f.Subjects) != 2 || !strings.HasPrefix(f.Subjects[0], "reported_event ") {
		t.Errorf("the subjects are %v, want the two reported_event rows", f.Subjects)
	}

	if f := findingAt(classifyRun(t, pool, "warned"), LocusRunErrorReported); f.Verdict != Absent ||
		!strings.Contains(f.Basis, "1 warning") {
		t.Errorf("a run with a warning alone reads %s: %s", f.Verdict, f.Basis)
	}
	if f := findingAt(classifyRun(t, pool, "clean"), LocusRunErrorReported); f.Verdict != Absent {
		t.Errorf("a run with nothing reported reads %s: %s", f.Verdict, f.Basis)
	}

	// A job's row: every run locus is set aside.
	if _, err := pool.Exec(context.Background(), `INSERT INTO jetsapi.pipeline_execution_status
		(pipeline_config_key, client, process_name, main_object_type, session_id, source_period_key, status,
		 failure_details, user_email, start_time, last_update)
		VALUES (0, 'client1', 'purge_data', '', 'job-row', 1, 'failed', 'it failed', 'test@test', $1, $1)`,
		now); err != nil {
		t.Fatal(err)
	}
	reportEvent(t, pool, "job-row", "error", "output_registration_failed", "not a run's")
	if f := findingAt(classifyRun(t, pool, "job-row"), LocusRunErrorReported); f.Verdict != NotEvaluable {
		t.Errorf("a job's row reads %s at the locus: %s", f.Verdict, f.Basis)
	}
}

// Where jetsapi.reported_event is not deployed the locus is not evaluable,
// rather than absent.
func TestRunErrorReportedWithoutTheTable(t *testing.T) {
	pool := freshDB(t, "triage_run_error_unreported", migratedTables)
	k := header(t, pool, "client1", "loader", "claims", "s1", "completed", now)
	workerRow(t, pool, k, "client1", "loader", "s1", ShardingStepId, 0, "completed", 10, 10, "", now)
	f := findingAt(classifyRun(t, pool, "s1"), LocusRunErrorReported)
	if f.Verdict != NotEvaluable || !strings.Contains(f.Basis, "not deployed") {
		t.Errorf("without the table the locus reads %s: %s", f.Verdict, f.Basis)
	}
}
