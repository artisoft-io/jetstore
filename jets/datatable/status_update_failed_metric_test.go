// The failed-run metrics the stack's pipeline alarms watch (run_failed_metric.go).
//
// The first two tests need no database. The last drives runs through CoordinateWork, so it
// needs JETS_TEST_DSN and is skipped otherwise.
package datatable

import (
	"context"
	"errors"
	"testing"
)

// recordFailedRunMetrics replaces the metric writer for the test and returns what it was
// asked to write.
func recordFailedRunMetrics(t *testing.T, err error) *[]string {
	t.Helper()
	var written []string
	saved := putFailedRunMetric
	putFailedRunMetric = func(name string) error {
		written = append(written, name)
		return err
	}
	t.Cleanup(func() { putFailedRunMetric = saved })
	return &written
}

func withFailedRunMetricNames(t *testing.T) {
	t.Helper()
	t.Setenv(EnvLoaderFailedMetric, "autoLoaderFailedTwo")
	t.Setenv(EnvServerFailedMetric, "autoServerFailedTwo")
}

// A failed run writes the loader metric when it is a loader run and the server metric
// otherwise; any other status writes nothing, and nothing is written when the stack named no
// metric.
func TestFailedRunMetric(t *testing.T) {
	withFailedRunMetricNames(t)
	cases := []struct {
		status   string
		isLoader bool
		want     string
	}{
		{"failed", true, "autoLoaderFailedTwo"},
		{"failed", false, "autoServerFailedTwo"},
		{"completed", true, ""},
		{"completed", false, ""},
		{"interrupted", false, ""},
		{"errors", false, ""},
		{"", false, ""},
	}
	for _, c := range cases {
		if got := failedRunMetric(c.status, c.isLoader); got != c.want {
			t.Errorf("failedRunMetric(%q, loader %v) = %q, want %q", c.status, c.isLoader, got, c.want)
		}
	}
	t.Setenv(EnvServerFailedMetric, "")
	if got := failedRunMetric("failed", false); got != "" {
		t.Errorf("with %s unset, failedRunMetric = %q, want none", EnvServerFailedMetric, got)
	}
}

// A metric that cannot be written is logged, and the status update is not affected: the
// writer's error goes nowhere else.
func TestEmitFailedRunMetricIsBestEffort(t *testing.T) {
	withFailedRunMetricNames(t)
	written := recordFailedRunMetrics(t, errors.New("stdout closed"))
	ca := &StatusUpdate{CpipesMode: true, CpipesEnv: map[string]any{"$INPUT_LOADER_STATUS_KEY": 7}}
	ca.emitFailedRunMetric("s1", "failed")
	ca.emitFailedRunMetric("s1", "completed")
	if len(*written) != 1 || (*written)[0] != "autoLoaderFailedTwo" {
		t.Errorf("wrote %v, want [autoLoaderFailedTwo]", *written)
	}
}

// Through CoordinateWork: each status case of status_update_interrupted_test.go writes the
// server metric once when the run is recorded failed, and nothing when it is recorded
// completed; a failed loader run writes the loader metric.
func TestCoordinateWorkWritesTheFailedRunMetric(t *testing.T) {
	pool := widenedTestPool(t, append(manifestRunTables, "input_loader_status")...)
	ctx := context.Background()
	withNoManifestUpload(t)
	withFailedRunMetricNames(t)

	for _, c := range statusCases {
		t.Run(c.name, func(t *testing.T) {
			written := recordFailedRunMetrics(t, nil)
			sessionId := "metric-" + caseId(c.name)
			peKey := seedRun(t, pool, sessionId, c.workerStatuses)
			ca := &StatusUpdate{
				CpipesMode: true,
				CpipesEnv:  map[string]any{"$SESSIONID": sessionId},
				Dbpool:     pool,
				PeKey:      peKey,
				Status:     c.inStatus,
				FileKey:    "in/example.csv",
			}
			if err := ca.CoordinateWork(); err != nil {
				t.Fatalf("CoordinateWork: %v", err)
			}
			var want []string
			if c.want == "failed" {
				want = []string{"autoServerFailedTwo"}
			}
			if len(*written) != len(want) || (len(want) == 1 && (*written)[0] != want[0]) {
				t.Errorf("recorded %q, wrote %v, want %v", c.want, *written, want)
			}
		})
	}

	t.Run("failed load", func(t *testing.T) {
		written := recordFailedRunMetrics(t, nil)
		sessionId := "metric-load-failed"
		peKey := seedRun(t, pool, sessionId, []string{"failed"})
		var ilKey int
		if err := pool.QueryRow(ctx, `INSERT INTO jetsapi.input_loader_status
			(object_type, table_name, client, file_key, source_period_key, session_id, status, user_email)
			VALUES ('claim', 'client_a_claims', 'client_a', 'in/example.csv', 1, $1, 'submitted', 'x@y.z')
			RETURNING key`, sessionId).Scan(&ilKey); err != nil {
			t.Fatalf("input_loader_status: %v", err)
		}
		ca := &StatusUpdate{
			CpipesMode: true,
			CpipesEnv: map[string]any{
				"$INPUT_LOADER_STATUS_KEY":  ilKey,
				"$CLIENT":                   "client_a",
				"$ORG":                      "",
				"$OBJECT_TYPE":              "claim",
				"$ORIGIN_SESSIONID":         "metric-origin",
				"$ORIGIN_SOURCE_PERIOD_KEY": 1,
				"${STAGING_TABLE_NAME}":     "client_a_claims",
				"$SESSIONID":                sessionId,
			},
			Dbpool:  pool,
			PeKey:   peKey,
			Status:  "failed",
			FileKey: "in/example.csv",
		}
		if err := ca.CoordinateWork(); err != nil {
			t.Fatalf("CoordinateWork: %v", err)
		}
		if len(*written) != 1 || (*written)[0] != "autoLoaderFailedTwo" {
			t.Errorf("wrote %v, want [autoLoaderFailedTwo]", *written)
		}
	})
}
