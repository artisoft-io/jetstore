package datatable

// cpipes_execution_status_details carries the step's errors, the sum of its
// worker rows' errors_count, and the records its rules rejected, the sum of their
// rejected_records_count, since release 4.1.32.
//
// Needs JETS_TEST_DSN; skipped otherwise.

import (
	"context"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// setErrorsCounts gives the run's worker rows their errors_count, by shard; nil
// leaves NULL.
func setErrorsCounts(t *testing.T, pool *pgxpool.Pool, peKey int, counts []*int64) {
	t.Helper()
	for i, n := range counts {
		if _, err := pool.Exec(context.Background(), `UPDATE jetsapi.pipeline_execution_details SET errors_count = $1
			WHERE pipeline_execution_status_key = $2 AND shard_id = $3`, n, peKey, i); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCpipesStatusDetailsTotalsTheErrors(t *testing.T) {
	pool := createTablesFromSchema(t, "pipeline_execution_status", "pipeline_execution_details",
		"cpipes_execution_status_details")
	ctx := context.Background()
	peKey := seedStepRows(t, pool, "s-errors", []stepWorker{
		{"reducing00", new(0), "completed", 100},
		{"reducing00", new(0), "completed", 100},
		{"reducing00", new(0), "completed", 100},
		{"reducing01", new(1), "completed", 5},
		{"reducing02", new(2), "completed", 5},
	})
	// A step with a node that has no count, one that met none, and one whose
	// operators report no errors.
	setErrorsCounts(t, pool, peKey, []*int64{new(int64(45)), new(int64(3)), nil, new(int64(0)), nil})
	if _, err := pool.Exec(ctx, `UPDATE jetsapi.pipeline_execution_details SET rejected_records_count = shard_id + 1
		WHERE pipeline_execution_status_key = $1 AND shard_id < 2`, peKey); err != nil {
		t.Fatal(err)
	}
	if err := insertCpipesStatusDetails(ctx, pool, "s-errors", peKey); err != nil {
		t.Fatal(err)
	}
	var rejected string
	if err := pool.QueryRow(ctx, `SELECT string_agg(coalesce(total_rejected_records_count::text, 'NULL'), ',' ORDER BY key)
		FROM jetsapi.cpipes_execution_status_details WHERE session_id = 's-errors'`).Scan(&rejected); err != nil {
		t.Fatal(err)
	}
	if rejected != "3,NULL,NULL" {
		t.Errorf("total_rejected_records_count is %s, want 3, NULL and NULL", rejected)
	}
	rows, err := pool.Query(ctx, `SELECT total_errors_count FROM jetsapi.cpipes_execution_status_details
		WHERE session_id = 's-errors' ORDER BY key`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []*int64
	for rows.Next() {
		var n *int64
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		got = append(got, n)
	}
	if want := []*int64{new(int64(48)), new(int64(0)), nil}; !reflect.DeepEqual(got, want) {
		t.Errorf("total_errors_count is %v, want 48, 0 and NULL", got)
	}
}

// A database whose update_db has not added the errors columns, to either table:
// the rows keep their step index and the status update does not fail.
func TestCpipesStatusDetailsWithoutTheErrorsColumns(t *testing.T) {
	for _, stmt := range []string{
		`ALTER TABLE jetsapi.pipeline_execution_details DROP COLUMN errors_count`,
		`ALTER TABLE jetsapi.cpipes_execution_status_details DROP COLUMN total_errors_count`,
		`ALTER TABLE jetsapi.pipeline_execution_details DROP COLUMN rejected_records_count`,
		`ALTER TABLE jetsapi.cpipes_execution_status_details DROP COLUMN total_rejected_records_count`,
	} {
		pool := createTablesFromSchema(t, "pipeline_execution_status", "pipeline_execution_details",
			"cpipes_execution_status_details")
		ctx := context.Background()
		peKey := seedStepRows(t, pool, "s-no-errors", []stepWorker{
			{"reducing00", new(1), "completed", 5},
			{"reducing00", new(0), "completed", 100},
		})
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
		if err := insertCpipesStatusDetails(ctx, pool, "s-no-errors", peKey); err != nil {
			t.Fatal(err)
		}
		want := []stepRow{{new(0), "reducing00", 1, 100}, {new(1), "reducing00", 1, 5}}
		if got := readStepRows(t, pool, "s-no-errors"); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, want %+v", stmt, got, want)
		}
	}
}
