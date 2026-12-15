package shadow

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/agentic/triage"
)

// A completed run whose status update reported an error raises one incident
// at run_error_reported, through the generated locus CHECK; the run that
// follows without an error ends the condition, and the next error raises a
// new incident.
func TestARunErrorReportedRaisesAnIncident(t *testing.T) {
	pool := freshDB(t, "shadow_run_error_reported", append(slices.Clone(runConditionTables), "reported_event"), true)
	ctx := context.Background()
	w := testWriter()
	report := func(session string) {
		if _, err := pool.Exec(ctx, `INSERT INTO jetsapi.reported_event
			(severity, source, event_code, client, session_id, message)
			VALUES ('error', 'status_update', 'output_registration_failed', 'client2', $1,
			        'while registering the outputs of the run: duplicate key')`, session); err != nil {
			t.Fatal(err)
		}
	}
	plantRun(t, pool, "r1", 0, false, 0, 0)
	report("r1")
	plantRun(t, pool, "r2", 1, false, 0, 0)
	report("r2")
	plantRun(t, pool, "r3", 2, false, 0, 0)
	plantRun(t, pool, "r4", 3, false, 0, 0)
	report("r4")
	for _, s := range []string{"r1", "r2", "r3", "r4"} {
		run(t, pool, &w, s)
	}
	got := incidentsAt(t, pool, triage.LocusRunErrorReported, "")
	if len(got) != 2 {
		t.Fatalf("two conditions of reported errors raised %v, want two incidents", got)
	}
	if b := basisOf(t, pool, got[0]); !strings.Contains(b, "output_registration_failed (1)") ||
		!strings.Contains(b, "duplicate key") {
		t.Errorf("the incident's basis does not carry the reported error:\n%s", b)
	}
	// The completed runs raised nothing at any other locus.
	var other int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.incident WHERE incident_locus <> $1`,
		triage.LocusRunErrorReported).Scan(&other); err != nil || other != 0 {
		t.Errorf("%d incidents at other loci (%v)", other, err)
	}
}
