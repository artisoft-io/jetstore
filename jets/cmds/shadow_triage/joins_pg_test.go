package main

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/agentic/observe"
	"github.com/artisoft-io/jetstore/jets/agentic/observe/feedfixture"
	"github.com/artisoft-io/jetstore/jets/dbtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

// One triage run over two departing deliveries of a feed and three failing runs
// of a process: one incident for each condition, one feed join and two run
// joins, each under its own key of the summary.
func TestATriageRunCountsFeedAndRunJoinsApart(t *testing.T) {
	dsn := os.Getenv("JETS_TEST_DSN")
	if dsn == "" {
		t.Skip("JETS_TEST_DSN not set; needs a throwaway Postgres")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := feedfixture.Install(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := audit.InstallSchema(ctx, db); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	feed, ok := feedfixture.FeedByTable(feedfixture.CumulativeDeclaredIncremental)
	if !ok {
		t.Fatal("the fixture has no such feed")
	}
	for i, d := range feed.Deliveries[:2] {
		if err := observe.InsertAnomaly(ctx, db, &observe.Anomaly{
			AnomalyId: fmt.Sprintf("a%d", i), DetectedAt: now, SessionId: d.SessionID,
			SubjectType: observe.SubjectFeed, SubjectRef: feed.TableName, SignalType: observe.SignalVolume,
			ObservedValue: "1", ExpectedBasis: "the declared size range", DetectorRef: "delivery_size@1",
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 3 {
		session, start := fmt.Sprintf("run-%d", i), now.Add(time.Duration(i-5)*time.Hour)
		var key int
		if err := db.QueryRow(ctx, `INSERT INTO jetsapi.pipeline_execution_status
			(pipeline_config_key, client, process_name, main_object_type, session_id, source_period_key, status,
			 user_email, start_time, last_update)
			VALUES (1, 'client2', 'loader', 'claims', $1, 1, 'failed', 'test', $2, $2) RETURNING key`,
			session, start).Scan(&key); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO jetsapi.pipeline_execution_details
			(pipeline_config_key, pipeline_execution_status_key, client, process_name, main_input_session_id,
			 session_id, source_period_key, shard_id, status, error_message, user_email, cpipes_step_id,
			 start_time, last_update)
			VALUES (1, $1, 'client2', 'loader', $2, $2, 1, 0, 'failed', 'boom', 'test', 'reducing01', $3, $3)`,
			key, session, start); err != nil {
			t.Fatal(err)
		}
	}

	sum := &summary{Census: map[string]locusCensus{}}
	if err := run(ctx, db, sum); err != nil {
		t.Fatal(err)
	}
	if sum.Runs != 5 || sum.Incidents != 2 || sum.FeedJoins != 1 || sum.RunJoins != 2 {
		t.Errorf("%d sessions, %d incidents, %d feed joins, %d run joins; want 5, 2, 1 and 2",
			sum.Runs, sum.Incidents, sum.FeedJoins, sum.RunJoins)
	}
	if sum.Regime != "aligned" {
		t.Errorf("the summary's purge regime is %q over three live runs with their workers, want aligned", sum.Regime)
	}
	var recorded int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM jetsapi.incident_join`).Scan(&recorded); err != nil {
		t.Fatal(err)
	}
	if recorded != 3 || sum.JoinsUnrecorded != 0 {
		t.Errorf("%d joins recorded and %d counted as not; want the 3 and none", recorded, sum.JoinsUnrecorded)
	}
}
