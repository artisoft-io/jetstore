// A loader run's input_loader_status row (updateInputLoaderStatus, input_loader_status.go),
// and a loader run whose sharding start failed (StatusUpdate.recoverLoaderEnv,
// status_update.go).
//
// Needs JETS_TEST_DSN; skipped otherwise.
package datatable

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// loaderRow is a loader run's input_loader_status row, as the File Loader Status screen shows it.
type loaderRow struct {
	status, errMessage  sql.NullString
	loadCount, badCount sql.NullInt64
}

func readLoaderRow(t *testing.T, pool *pgxpool.Pool, ilKey any) loaderRow {
	t.Helper()
	var r loaderRow
	if err := pool.QueryRow(context.Background(), `SELECT status, error_message, load_count, bad_row_count
		FROM jetsapi.input_loader_status WHERE key = $1`, ilKey).
		Scan(&r.status, &r.errMessage, &r.loadCount, &r.badCount); err != nil {
		t.Fatalf("input_loader_status: %v", err)
	}
	return r
}

// A failed loader run none of whose workers finished has no row of
// cpipes_execution_status_details; its input_loader_status row is recorded failed with the
// failure details all the same, its counts left empty. A run with a finished worker is
// recorded with its counts, as it was.
func TestALoaderRunWithNoFinishedWorkerIsRecorded(t *testing.T) {
	pool := widenedTestPool(t, originSessionTables...)
	withNoManifestUpload(t)

	for _, c := range []struct {
		name           string
		workerStatuses []string
		origin         string
		wantCount      sql.NullInt64
	}{
		{"none-finished", []string{"in progress", "in progress"}, "1762500000101", sql.NullInt64{}},
		{"none-ran", nil, "1762500000102", sql.NullInt64{}},
		{"one-finished", []string{"failed", "in progress"}, "1762500000103", sql.NullInt64{Int64: 10, Valid: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ca, _ := newLoadStatusUpdate(t, pool, "no-details-"+c.name, "failed", c.workerStatuses, c.origin)
			ca.FailureDetails = "the load stopped"
			if err := ca.CoordinateWork(); err != nil {
				t.Fatalf("CoordinateWork: %v", err)
			}
			got := readLoaderRow(t, pool, ca.CpipesEnv["$INPUT_LOADER_STATUS_KEY"])
			if got.status.String != "failed" || got.errMessage.String == "" || got.loadCount != c.wantCount {
				t.Errorf("input_loader_status %+v; want failed, an error message, load_count %+v", got, c.wantCount)
			}
			if c.wantCount.Valid && got.badCount != (sql.NullInt64{Int64: 0, Valid: true}) {
				t.Errorf("bad_row_count %+v, want 0", got.badCount)
			}
		})
	}
}

// The status update the sharding start's catch makes (runStartSharingTask): the errorUpdate
// the apiserver passed, so cpipesMode, no_notifications and no cpipes env, and the run still
// pending or submitted with no worker row. A loader run takes the path its own failed status
// update takes: the loader's failed-run metric, input_loader_status recorded failed with the
// failure details, and the loaded file registered. A run that is not a loader run is recorded
// as before, with no env and the server's metric.
func TestALoaderRunWhoseShardingStartFailedIsALoaderFailure(t *testing.T) {
	pool := widenedTestPool(t, originSessionTables...)
	ctx := context.Background()
	withNoManifestUpload(t)
	withFailedRunMetricNames(t)

	startFailure := func(peKey int, fileKey string) *StatusUpdate {
		return &StatusUpdate{
			CpipesMode:               true,
			NotifyApiGatewayOverride: "no_notifications",
			Dbpool:                   pool,
			PeKey:                    peKey,
			Status:                   "failed",
			FileKey:                  fileKey,
			FailureDetails:           "while starting the sharding: no such file",
		}
	}

	for _, runStatus := range []string{"pending", "submitted"} {
		t.Run(runStatus, func(t *testing.T) {
			written := recordFailedRunMetrics(t, nil)
			origin := map[string]string{"pending": "1762500000111", "submitted": "1762500000112"}[runStatus]
			load, _ := newLoadStatusUpdate(t, pool, "start-failed-"+runStatus, "failed", nil, origin)
			ilKey := load.CpipesEnv["$INPUT_LOADER_STATUS_KEY"]
			provider, err := json.Marshal(map[string]any{"type": "default", "env": load.CpipesEnv})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `UPDATE jetsapi.input_registry SET schema_provider_json = $1
				WHERE key = (SELECT main_input_registry_key FROM jetsapi.pipeline_execution_status WHERE key = $2)`,
				string(provider), load.PeKey); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `UPDATE jetsapi.pipeline_execution_status SET status = $1 WHERE key = $2`,
				runStatus, load.PeKey); err != nil {
				t.Fatal(err)
			}

			ca := startFailure(load.PeKey, load.FileKey)
			if err := ca.CoordinateWork(); err != nil {
				t.Fatalf("CoordinateWork: %v", err)
			}
			if len(*written) != 1 || (*written)[0] != "autoLoaderFailedTwo" {
				t.Errorf("wrote %v, want [autoLoaderFailedTwo]", *written)
			}
			if o := readRunOutcome(t, pool, load.PeKey, "loader-start-failed-"+runStatus); o.status != "failed" {
				t.Errorf("the run is %q, want failed", o.status)
			}
			got := readLoaderRow(t, pool, ilKey)
			if got.status.String != "failed" || got.errMessage.String != ca.FailureDetails || got.loadCount.Valid {
				t.Errorf("input_loader_status %+v; want failed, %q, no load_count", got, ca.FailureDetails)
			}
			if files := readFileRegistrations(t, pool, origin); len(files) != 1 || files[0].fileKey != load.FileKey {
				t.Errorf("input_registry rows of the origin session %+v, want the loaded file", files)
			}
		})
	}

	t.Run("not a loader run", func(t *testing.T) {
		written := recordFailedRunMetrics(t, nil)
		other := seedRun(t, pool, "start-failed-not-a-load", nil)
		if _, err := pool.Exec(ctx, `UPDATE jetsapi.input_registry SET schema_provider_json = '{"env": {"$CLIENT": "client_b"}}'
			WHERE key = (SELECT main_input_registry_key FROM jetsapi.pipeline_execution_status WHERE key = $1)`,
			other); err != nil {
			t.Fatal(err)
		}
		ca := startFailure(other, "in/example.csv")
		if err := ca.CoordinateWork(); err != nil {
			t.Fatalf("CoordinateWork: %v", err)
		}
		if len(*written) != 1 || (*written)[0] != "autoServerFailedTwo" || ca.CpipesEnv != nil {
			t.Errorf("wrote %v with cpipes env %v, want [autoServerFailedTwo] and none", *written, ca.CpipesEnv)
		}
	})
}
