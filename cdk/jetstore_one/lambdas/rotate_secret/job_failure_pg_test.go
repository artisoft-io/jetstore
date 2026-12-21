package main

// A failed step recorded as a failed job (since 2026-12-17), against a scratch
// database migrated from jets_schema.json, and read by shadow triage as the
// agent layer reads it.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/agentic/shadow"
	"github.com/artisoft-io/jetstore/jets/agentic/triage"
	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

// jobRow is a job's pipeline_execution_status row and its session's
// registration, as text.
type jobRow struct {
	session, process, client, status, details, class, source, sourceType string
	configKey                                                            int
	inputSession                                                         *string
}

func (s *scratch) jobRows(t *testing.T) []jobRow {
	t.Helper()
	rows, err := s.pool.Query(context.Background(), `SELECT pe.session_id, pe.process_name, pe.client, pe.status,
			pe.failure_details, pe.failure_class, pe.failure_source, sr.source_type, pe.pipeline_config_key,
			pe.input_session_id
		FROM jetsapi.pipeline_execution_status pe
		JOIN jetsapi.session_registry sr ON sr.session_id = pe.session_id
		ORDER BY pe.key`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []jobRow
	for rows.Next() {
		var r jobRow
		if err := rows.Scan(&r.session, &r.process, &r.client, &r.status, &r.details, &r.class, &r.source,
			&r.sourceType, &r.configKey, &r.inputSession); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// reportedSessions are the session ids of jetsapi.reported_event's rows, ""
// for none.
func (s *scratch) reportedSessions(t *testing.T) []string {
	t.Helper()
	rows, err := s.pool.Query(context.Background(),
		`SELECT coalesce(session_id, '') FROM jetsapi.reported_event ORDER BY key`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		out = append(out, id)
	}
	return out
}

// A failed test of the database secret is one failed job with no client
// under a session of its own, and the reported event carries that session.
// No secret value is in either. On a database with the CHECK constraints
// that refuse an empty client, none of which is on a table a job's failure
// writes.
func TestAFailedStepIsAFailedJob(t *testing.T) {
	s := newScratch(t, "current-pw-10")
	ctx := context.Background()
	var checks int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM pg_constraint
		WHERE conname LIKE '%\_client\_not\_empty' AND connamespace = 'jetsapi'::regnamespace`).Scan(&checks); err != nil {
		t.Fatal(err)
	}
	if checks < 8 {
		t.Fatalf("the scratch database has %d client_not_empty constraints, want the 8 of jets_schema.json", checks)
	}
	sm := s.store("current-pw-10", "pending-pw-10")
	logged := logs(t)
	err := rotate(ctx, sm, dbEvent("testSecret"))
	if err == nil || !strings.Contains(err.Error(), "failed to test the database connection") {
		t.Fatalf("the step returned %v", err)
	}
	jobs := s.jobRows(t)
	if len(jobs) != 1 {
		t.Fatalf("%d job rows: %+v\n%s", len(jobs), jobs, logged)
	}
	j := jobs[0]
	if j.process != datatable.JobRotateSecret || j.client != "" || j.status != "failed" || j.configKey != 0 ||
		j.inputSession != nil || j.class != datatable.FailureClassJobFailed || j.source != datatable.FailureSourceJob ||
		j.sourceType != datatable.SessionSourceTypeJob {
		t.Errorf("the job row: %+v", j)
	}
	for _, want := range []string{"the rotation of the database secret " + testDbSecret + "-Xyz12 failed at step testSecret",
		"password authentication failed", "secret role database, version v2",
		"the database password's revert: nothing_to_revert"} {
		if !strings.Contains(j.details, want) {
			t.Errorf("the job's failure details have no %q:\n%s", want, j.details)
		}
	}
	if got := s.reportedSessions(t); len(got) != 1 || got[0] != j.session {
		t.Errorf("the reported event is under sessions %v, want %s", got, j.session)
	}
	if !strings.Contains(logged.String(), "Recorded the failure as a failed job under session "+j.session) {
		t.Errorf("the log does not name the job's session:\n%s", logged)
	}
	reported := s.reported(t)
	for _, secret := range []string{"current-pw-10", "pending-pw-10"} {
		if strings.Contains(j.details, secret) || strings.Contains(reported[0], secret) ||
			strings.Contains(logged.String(), secret) || strings.Contains(err.Error(), secret) {
			t.Errorf("%s is in the job's row, the event, the log or the error", secret)
		}
	}
	if strings.Contains(j.details, "000000000000") {
		t.Error("the job's row names the account")
	}
}

// Shadow triage, as the agent layer runs it, raises one incident for the
// failure, at job_failed: the reported event on the job's session raises no
// second one at run_error_reported. A second failure of the rotation joins
// the first's incident.
func TestARotationFailureRaisesOneIncident(t *testing.T) {
	s := newScratch(t, "current-pw-11")
	ctx := context.Background()
	if err := audit.InstallSchema(ctx, s.pool); err != nil {
		t.Fatalf("installing the agentic tables: %v", err)
	}
	sm := s.store("current-pw-11", "pending-pw-11")
	for range 2 {
		if err := rotate(ctx, sm, dbEvent("testSecret")); err == nil {
			t.Fatal("testSecret succeeded")
		}
	}
	jobs := s.jobRows(t)
	if len(jobs) != 2 || jobs[0].session == jobs[1].session {
		t.Fatalf("two failures recorded %+v, want two jobs under two sessions", jobs)
	}
	w := shadow.DefaultWriter()
	w.Actor = "triage@test"
	w.Baseline = 0
	now := time.Now().UTC().Add(time.Minute)
	w.Now = func() time.Time { return now }

	first, err := w.Run(ctx, s.pool, jobs[0].session)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Written) != 1 || first.Written[0].Locus != triage.LocusJobFailed ||
		first.Written[0].IncidentId != shadow.IncidentIdFor(jobs[0].session, triage.LocusJobFailed) {
		t.Fatalf("the first failure wrote %+v, want one incident at job_failed", first.Written)
	}
	for _, f := range first.Report.Findings {
		if f.Locus == triage.LocusRunErrorReported && f.Verdict != triage.NotEvaluable {
			t.Errorf("run_error_reported on the job's session is %s: %s", f.Verdict, f.Basis)
		}
	}
	second, err := w.Run(ctx, s.pool, jobs[1].session)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Written) != 0 || len(second.Grouped) != 1 {
		t.Errorf("the second failure wrote %+v, grouped %v; want it joined to the first's incident",
			second.Written, second.Grouped)
	}
	var incidents int
	var process, client string
	if err := s.pool.QueryRow(ctx, `SELECT count(*), min(incident_process_name), min(incident_client)
		FROM jetsapi.incident`).Scan(&incidents, &process, &client); err != nil {
		t.Fatal(err)
	}
	if incidents != 1 || process != datatable.JobRotateSecret || client != "" {
		t.Errorf("%d incidents, process %q, client %q; want one, rotate_secret, no client", incidents, process, client)
	}
}

// A failed job that cannot be written changes nothing the step returns, and
// the event is still reported, under no session.
func TestAJobThatCannotBeRecorded(t *testing.T) {
	s := newScratch(t, "current-pw-12")
	ctx := context.Background()
	sm := s.store("current-pw-12", "pending-pw-12")
	want := rotate(ctx, sm, dbEvent("testSecret"))
	purgetest.Exec(t, s.pool, `DELETE FROM jetsapi.reported_event`)
	purgetest.Exec(t, s.pool, `DROP TABLE jetsapi.session_registry CASCADE`)
	logged := logs(t)
	err := rotate(ctx, sm, dbEvent("testSecret"))
	if err == nil || want == nil || err.Error() != want.Error() {
		t.Errorf("the step returned %v, want %v", err, want)
	}
	if !strings.Contains(logged.String(), "The failure was not recorded as a failed job") {
		t.Errorf("the failed record is not logged:\n%s", logged)
	}
	if got := s.reportedSessions(t); len(got) != 1 || got[0] != "" {
		t.Errorf("the event is under sessions %v, want one with none", got)
	}
}
