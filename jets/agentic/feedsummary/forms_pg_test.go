package feedsummary

// The findings the claim-set checks make when the run that read a delivery
// dropped records with its retain window, end to end against a real Postgres.
// Run as fixture_pg_test.go says.

import (
	"context"
	"slices"
	"testing"

	"github.com/artisoft-io/jetstore/jets/agentic/observe/feedfixture"
	"github.com/artisoft-io/jetstore/jets/agentic/shadow"
	"github.com/jackc/pgx/v5"
)

// A feed that departs from nothing, whose last two deliveries were read by runs
// with a retain window of 120 days: the first dropped six records older than
// it, and the second every record with a date. The detectors store a count of
// records and a lower bound, and the summary reads both.
func TestTheSummaryOfRecordsDroppedByARetainWindow(t *testing.T) {
	pool := freshDB(t, "feedsummary_dropped")
	ctx := context.Background()
	if _, err := feedfixture.InstallUnderPipelineRuns(ctx, pool); err != nil {
		t.Fatal(err)
	}
	feed, _ := feedfixture.FeedByTable(feedfixture.SiblingIncremental)
	ws := sessionsOf(feed)
	first, second := ws[len(ws)-2], ws[len(ws)-1]
	for session, dropped := range map[string]int{first: 6, second: 40} {
		tag, err := pool.Exec(ctx, `INSERT INTO jetsapi.pipeline_execution_details (pipeline_config_key,
			pipeline_execution_status_key, client, process_name, main_input_session_id, session_id,
			source_period_key, status, user_email, retain_window_column, retain_window_days_before,
			retain_window_days_after, dropped_no_date_count, dropped_before_window_count, dropped_after_window_count)
			SELECT 1, key, client, process_name, $2, session_id, 1, 'completed', 'system', 'fx:service_date', 120, 0, 0, $3, 0
			  FROM jetsapi.pipeline_execution_status WHERE session_id = $1`,
			feedfixture.RunSessionOf(session), session, dropped)
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("%d runs read %s: %v", tag.RowsAffected(), session, err)
		}
	}
	// Nothing of the second reached the claim table.
	if _, err := pool.Exec(ctx, "DELETE FROM "+pgx.Identifier{feed.ClaimTable}.Sanitize()+" WHERE session_id = $1",
		feedfixture.RunSessionOf(second)); err != nil {
		t.Fatal(err)
	}
	triaged(t, pool)

	stored := func(session string) []string {
		rows, err := pool.Query(ctx, `SELECT anomaly_observed_value FROM jetsapi.anomaly
			WHERE anomaly_session_id = $1 ORDER BY 1`, session)
		if err != nil {
			t.Fatal(err)
		}
		out, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if a, b := stored(first), stored(second); !slices.Equal(a, []string{"6 records outside"}) ||
		!slices.Equal(b, []string{"40 records outside", "more than 120 days"}) {
		t.Fatalf("the detectors stored %q and %q", a, b)
	}

	id := shadow.IncidentIdFor(first, departsLocus)
	in, flat := summaryOf(t, pool, id)
	if in.Condition == nil || in.Condition.Held != 2 {
		t.Fatalf("%+v", in.Condition)
	}
	says(t, id, flat,
		"The run that read the delivery dropped 6 records dated outside the declared span of dates of service; the declaration allows none.",
		"the newest date of service was more than 120 days behind the arrival in one of the two deliveries;",
		"the records dropped as dated outside the declared span ranged from 6 to 40 in each of the two deliveries.")
	wantUnsaid(t, flat, "could not be read back")

	deleteDelivery(t, pool, first)
	_, flat = summaryOf(t, pool, id)
	says(t, id, flat,
		"The newest date of service is more than 120 days behind the delivery's arrival: the run that read the "+
			"delivery dropped every record with a date of service as older than that; the declaration allows at most 30 days.")
	wantUnsaid(t, flat, "could not be read back")
}
