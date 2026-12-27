package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/agentic/shadow"
	"github.com/artisoft-io/jetstore/jets/agentic/triage"
	"github.com/artisoft-io/jetstore/jets/dbtest"
	"github.com/artisoft-io/jetstore/jets/errorcode"
	"github.com/artisoft-io/jetstore/jets/schema"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Several runs of a process triaged by one command, against a real Postgres:
// where the incident of a run condition is written when the runs selected
// together were never classified before.

// runDB is a database with the execution record and the agentic tables.
func runDB(t *testing.T, name string) *pgxpool.Pool {
	t.Helper()
	if os.Getenv("JETS_TEST_DSN") == "" {
		t.Skip("JETS_TEST_DSN not set; needs a throwaway Postgres")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dbtest.DSN(t, dbtest.CreateDatabase(t, name)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	raw, err := os.ReadFile("../../jets_schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var defs []schema.TableDefinition
	if err := json.Unmarshal(raw, &defs); err != nil {
		t.Fatal(err)
	}
	for i := range defs {
		switch defs[i].TableName {
		case "pipeline_execution_status", "pipeline_execution_details", "process_errors", "source_config",
			"input_registry":
			if err := defs[i].UpdateTableSchema(db, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := audit.InstallSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	return db
}

// plant writes run n of process loader, started n hours after twelve hours ago:
// a failed run has a failed worker and a row of the mapping code, a clean one
// neither.
func plant(t *testing.T, db *pgxpool.Pool, n int, failed bool) string {
	t.Helper()
	ctx := context.Background()
	session, start := fmt.Sprintf("run-%d", n), time.Now().UTC().Add(time.Duration(n-12)*time.Hour)
	status, out, msg := "completed", 1000, ""
	if failed {
		status, out, msg = "failed", 0, "boom"
	}
	var key int
	if err := db.QueryRow(ctx, `INSERT INTO jetsapi.pipeline_execution_status
		(pipeline_config_key, client, process_name, main_object_type, session_id, source_period_key, status,
		 user_email, start_time, last_update)
		VALUES (1, 'client2', 'loader', 'claims', $1, 1, $2, 'test', $3, $3) RETURNING key`,
		session, status, start).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO jetsapi.pipeline_execution_details
		(pipeline_config_key, pipeline_execution_status_key, client, process_name, main_input_session_id,
		 session_id, source_period_key, shard_id, status, error_message, user_email, cpipes_step_id,
		 input_records_count, output_records_count, start_time, last_update)
		VALUES (1, $1, 'client2', 'loader', $2, $2, 1, 0, $3, $4, 'test', 'reducing01', 1000, $5, $6, $6)`,
		key, session, status, msg, out, start); err != nil {
		t.Fatal(err)
	}
	if failed {
		if _, err := db.Exec(ctx, `INSERT INTO jetsapi.process_errors
			(pipeline_execution_status_key, session_id, row_jets_key, error_message, shard_id, operator_type)
			VALUES ($1, $2, 'k', $3, 0, 'map_record')`, key, session,
			errorcode.MapRecordPrefix+"error mapping column c at output position 1: bad"); err != nil {
			t.Fatal(err)
		}
	}
	return session
}

// triageWindow is one run of the command over its window, at most limited runs.
func triageWindow(t *testing.T, db *pgxpool.Pool, limited int) *summary {
	t.Helper()
	was := *limit
	*limit = limited
	defer func() { *limit = was }()
	sum := &summary{Census: map[string]locusCensus{}}
	if err := run(context.Background(), db, sum); err != nil {
		t.Fatal(err)
	}
	return sum
}

// failedAt and codeAt are the incident ids of a planted failed run at its two
// loci.
func failedAt(session string) string { return shadow.IncidentIdFor(session, triage.LocusWorkerFailed) }
func codeAt(session string) string {
	return shadow.IncidentIdForCode(session, triage.LocusPerRecordFailuresReported, errorcode.CodeMappingColumn)
}

// incidentDates reads every incident's id and detection date.
func incidentDates(t *testing.T, db *pgxpool.Pool) map[string]time.Time {
	t.Helper()
	rows, err := db.Query(context.Background(), `SELECT incident_id, incident_detected_at FROM jetsapi.incident`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var id string
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			t.Fatal(err)
		}
		out[id] = at
	}
	return out
}

func wantIncidents(t *testing.T, db *pgxpool.Pool, when string, want ...string) map[string]time.Time {
	t.Helper()
	got := incidentDates(t, db)
	slices.Sort(want)
	if ids := slices.Sorted(maps.Keys(got)); !slices.Equal(ids, want) {
		t.Errorf("%s: incidents %v, want %v", when, ids, want)
	}
	return got
}

// Three failed runs triaged together for the first time are one condition per
// key, whose incident is on the first of them, and triaging them again leaves
// the ids and the dates as they are.
func TestRunsTriagedTogetherRaiseTheFirst(t *testing.T) {
	db := runDB(t, "triage_order_first")
	first := plant(t, db, 1, true)
	plant(t, db, 2, true)
	plant(t, db, 3, true)
	sum := triageWindow(t, db, 200)
	if sum.Runs != 3 || sum.Incidents != 2 || sum.RunJoins != 4 {
		t.Errorf("%d runs, %d incidents, %d joins; want 3, 2 and 4", sum.Runs, sum.Incidents, sum.RunJoins)
	}
	was := wantIncidents(t, db, "three runs together", failedAt(first), codeAt(first))
	triageWindow(t, db, 200)
	if again := wantIncidents(t, db, "the same three again", failedAt(first), codeAt(first)); !maps.EqualFunc(was, again,
		time.Time.Equal) {
		t.Errorf("the dates moved from %v to %v", was, again)
	}
}

// A clean run and a failed run after it, triaged together while an earlier
// failure holds an incident: the clean run ends that condition, so the new
// failure has an incident of its own and does not join the ended one's.
func TestACleanRunTriagedWithTheNextFailureEndsTheCondition(t *testing.T) {
	db := runDB(t, "triage_order_ended")
	first := plant(t, db, 1, true)
	triageWindow(t, db, 200)
	plant(t, db, 2, false)
	next := plant(t, db, 3, true)
	sum := triageWindow(t, db, 200)
	wantIncidents(t, db, "after the clean run", failedAt(first), codeAt(first), failedAt(next), codeAt(next))
	if sum.RunJoins != 0 {
		t.Errorf("%d joins to a condition the clean run ended, want none", sum.RunJoins)
	}
}

// Two failures triaged together after a person's verdict are one new condition
// member's incident and a join to it, not one incident each.
func TestRunsTriagedTogetherAfterAVerdictRaiseOne(t *testing.T) {
	db := runDB(t, "triage_order_verdict")
	ctx := context.Background()
	first := plant(t, db, 1, true)
	triageWindow(t, db, 200)
	for _, id := range []string{failedAt(first), codeAt(first)} {
		var status string
		if err := db.QueryRow(ctx, `SELECT status FROM jetsapi.incident WHERE incident_id = $1`, id).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if _, err := audit.RecordIncidentTransition(ctx, db, &audit.IncidentTransition{
			IncidentEventId: "ie_person_" + id, IncidentRef: id, FromStatus: status,
			ToStatus: audit.IncidentSuppressedAsBenign, Actor: "reviewer@example.com", ActorKind: audit.ActorHuman,
			TransitionedAt: time.Now().UTC(), Rationale: "expected",
		}); err != nil {
			t.Fatal(err)
		}
	}
	second := plant(t, db, 2, true)
	plant(t, db, 3, true)
	triageWindow(t, db, 200)
	wantIncidents(t, db, "after the verdict", failedAt(first), codeAt(first), failedAt(second), codeAt(second))
}

// -limit keeps the newest runs. The incident is on the first of the runs
// classified, and the older run, classified later, joins it: an incident
// already written does not move.
func TestTheLimitKeepsTheNewestRuns(t *testing.T) {
	db := runDB(t, "triage_order_limit")
	plant(t, db, 1, true)
	second := plant(t, db, 2, true)
	plant(t, db, 3, true)
	if sum := triageWindow(t, db, 2); sum.Runs != 2 || sum.RunsLeftOut != 1 {
		t.Errorf("under a limit of 2: %d runs classified, %d left out; want 2 and 1", sum.Runs, sum.RunsLeftOut)
	}
	was := wantIncidents(t, db, "the newest two", failedAt(second), codeAt(second))
	if sum := triageWindow(t, db, 200); sum.Incidents != 0 || sum.RunJoins != 4 || sum.AlreadyRaised != 2 ||
		sum.RunsLeftOut != 0 {
		t.Errorf("all three: %d incidents, %d joins, %d already raised, %d left out; want 0, 4, 2 and 0", sum.Incidents,
			sum.RunJoins, sum.AlreadyRaised, sum.RunsLeftOut)
	}
	if again := wantIncidents(t, db, "all three", failedAt(second), codeAt(second)); !maps.EqualFunc(was, again, time.Time.Equal) {
		t.Errorf("the dates moved from %v to %v", was, again)
	}
}

// A dry run over runs no triage has classified reports what the real run then
// writes and joins, and writes nothing.
func TestADryRunReportsWhatTheRealRunWrites(t *testing.T) {
	db := runDB(t, "triage_dry_run")
	first := plant(t, db, 1, true)
	plant(t, db, 2, true)
	plant(t, db, 3, false)
	next := plant(t, db, 4, true)
	plant(t, db, 5, true)

	*dryRun = true
	defer func() { *dryRun = false }()
	dry := triageWindow(t, db, 200)
	wantIncidents(t, db, "a dry run")
	*dryRun = false
	sum := triageWindow(t, db, 200)
	wantIncidents(t, db, "the real run", failedAt(first), codeAt(first), failedAt(next), codeAt(next))
	if dry.Incidents != sum.Incidents || dry.Hypotheses != sum.Hypotheses || dry.RunJoins != sum.RunJoins ||
		dry.AlreadyRaised != sum.AlreadyRaised {
		t.Errorf("the dry run reports %d incidents, %d hypotheses, %d joins and %d already raised; the real run "+
			"writes %d, %d, %d and %d", dry.Incidents, dry.Hypotheses, dry.RunJoins, dry.AlreadyRaised,
			sum.Incidents, sum.Hypotheses, sum.RunJoins, sum.AlreadyRaised)
	}
}
