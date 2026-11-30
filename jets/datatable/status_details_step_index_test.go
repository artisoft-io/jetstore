package datatable

// cpipes_execution_status_details has a row per step, and a step is its
// cpipes_step_index and its cpipes_step_id since release 4.1.26: two steps
// that read the same step share a cpipes_step_id, and were one row, their
// nodes and counts summed. Worker rows with no step index group by
// cpipes_step_id alone, as before, and so does a database without the column.
// The row carries the step index in a column of its own, NULL when its worker
// rows carry none or the database has no such column.
//
// Needs JETS_TEST_DSN; skipped otherwise.

import (
	"context"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// seedStepRows writes a run's pipeline_execution_status row and one worker row
// per entry of workers, and returns the run's key.
func seedStepRows(t *testing.T, pool *pgxpool.Pool, sessionId string, workers []stepWorker) int {
	t.Helper()
	ctx := context.Background()
	var peKey int
	if err := pool.QueryRow(ctx, `INSERT INTO jetsapi.pipeline_execution_status
		(pipeline_config_key, main_input_registry_key, merged_input_registry_keys, client, process_name,
		 main_object_type, session_id, source_period_key, status, user_email)
		VALUES (1, 1, '{}', 'acme', 'myprocess', 'claim', $1, 1, 'submitted', 'x@y.z')
		RETURNING key`, sessionId).Scan(&peKey); err != nil {
		t.Fatalf("pipeline_execution_status: %v", err)
	}
	for i, w := range workers {
		if _, err := pool.Exec(ctx, `INSERT INTO jetsapi.pipeline_execution_details
			(pipeline_config_key, pipeline_execution_status_key, client, process_name,
			 main_input_session_id, session_id, source_period_key, shard_id, status, user_email,
			 cpipes_step_id, input_records_count, output_records_count, input_files_size_mb,
			 input_bad_records_count)
			VALUES (1, $1, 'acme', 'myprocess', $2, $2, 1, $3, $4, 'x@y.z', $5, $6, $6, 1, 0)`,
			peKey, sessionId, i, w.status, w.stepId, w.records); err != nil {
			t.Fatalf("pipeline_execution_details: %v", err)
		}
		if w.stepIndex != nil {
			if _, err := pool.Exec(ctx, `UPDATE jetsapi.pipeline_execution_details SET cpipes_step_index = $1
				WHERE pipeline_execution_status_key = $2 AND shard_id = $3`, *w.stepIndex, peKey, i); err != nil {
				t.Fatalf("cpipes_step_index: %v", err)
			}
		}
	}
	return peKey
}

type stepWorker struct {
	stepId    string
	stepIndex *int
	status    string
	records   int
}

// stepRow is a row of cpipes_execution_status_details, as the test reads it.
type stepRow struct {
	Index   *int
	StepId  string
	Nodes   int
	Records int64
}

func readStepRows(t *testing.T, pool *pgxpool.Pool, sessionId string) []stepRow {
	t.Helper()
	// The step index through to_jsonb, so that a table without the column reads
	// as NULL rather than failing.
	rows, err := pool.Query(context.Background(), `SELECT (to_jsonb(d) ->> 'cpipes_step_index')::int,
		cpipes_step_id, nbr_nodes, total_input_records_count
		FROM jetsapi.cpipes_execution_status_details d WHERE session_id = $1 ORDER BY key`, sessionId)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []stepRow
	for rows.Next() {
		var r stepRow
		if err := rows.Scan(&r.Index, &r.StepId, &r.Nodes, &r.Records); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestCpipesStatusDetailsHasARowPerStep(t *testing.T) {
	pool := createTablesFromSchema(t, "pipeline_execution_status", "pipeline_execution_details",
		"cpipes_execution_status_details")
	ctx := context.Background()
	idx := func(i int) *int { return &i }

	// Steps 1 and 2 both read reducing00, as the sharding step 0 does; step 3
	// reads step 1's output. Keys follow the steps, and a worker in progress is
	// not counted.
	peKey := seedStepRows(t, pool, "s-index", []stepWorker{
		{"reducing00", idx(2), "completed", 7},
		{"reducing00", idx(0), "completed", 100},
		{"reducing00", idx(0), "completed", 100},
		{"reducing00", idx(1), "completed", 5},
		{"reducing00", idx(1), "completed", 5},
		{"reducing00", idx(1), "in progress", 5},
		{"reducing01", idx(3), "completed", 9},
	})
	if err := insertCpipesStatusDetails(ctx, pool, "s-index", peKey); err != nil {
		t.Fatal(err)
	}
	want := []stepRow{{idx(0), "reducing00", 2, 200}, {idx(1), "reducing00", 2, 10}, {idx(2), "reducing00", 1, 7},
		{idx(3), "reducing01", 1, 9}}
	if got := readStepRows(t, pool, "s-index"); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}

	// Rows written before the step index was recorded have none, and group by
	// cpipes_step_id alone, as they did.
	peKey = seedStepRows(t, pool, "s-legacy", []stepWorker{
		{"reducing00", nil, "completed", 100},
		{"reducing00", nil, "completed", 5},
		{"reducing01", nil, "failed", 9},
	})
	if err := insertCpipesStatusDetails(ctx, pool, "s-legacy", peKey); err != nil {
		t.Fatal(err)
	}
	want = []stepRow{{nil, "reducing00", 2, 105}, {nil, "reducing01", 1, 9}}
	if got := readStepRows(t, pool, "s-legacy"); !reflect.DeepEqual(got, want) {
		t.Errorf("legacy rows: got %+v, want %+v", got, want)
	}
}

// On a database whose update_db has not added cpipes_step_index, to either
// table, the rows group by cpipes_step_id alone, and the status update does not
// fail.
func TestCpipesStatusDetailsWithoutTheStepIndexColumn(t *testing.T) {
	pool := createTablesFromSchema(t, "pipeline_execution_status", "pipeline_execution_details",
		"cpipes_execution_status_details")
	ctx := context.Background()
	peKey := seedStepRows(t, pool, "s-old-db", []stepWorker{
		{"reducing00", nil, "completed", 100},
		{"reducing00", nil, "completed", 5},
	})
	for _, stmt := range []string{
		`ALTER TABLE jetsapi.pipeline_execution_details DROP COLUMN cpipes_step_index`,
		`ALTER TABLE jetsapi.cpipes_execution_status_details DROP COLUMN cpipes_step_index`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := insertCpipesStatusDetails(ctx, pool, "s-old-db", peKey); err != nil {
		t.Fatal(err)
	}
	want := []stepRow{{nil, "reducing00", 2, 105}}
	if got := readStepRows(t, pool, "s-old-db"); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// A database whose worker rows carry the step index and whose
// cpipes_execution_status_details has no column for it (update_db run with a
// schema of release 4.1.26 before the column): the rows group by both, as
// they do with the column, and are written without the index.
func TestCpipesStatusDetailsWithoutItsOwnStepIndexColumn(t *testing.T) {
	pool := createTablesFromSchema(t, "pipeline_execution_status", "pipeline_execution_details",
		"cpipes_execution_status_details")
	ctx := context.Background()
	idx := func(i int) *int { return &i }
	peKey := seedStepRows(t, pool, "s-mid-db", []stepWorker{
		{"reducing00", idx(1), "completed", 5},
		{"reducing00", idx(0), "completed", 100},
	})
	if _, err := pool.Exec(ctx,
		`ALTER TABLE jetsapi.cpipes_execution_status_details DROP COLUMN cpipes_step_index`); err != nil {
		t.Fatal(err)
	}
	if err := insertCpipesStatusDetails(ctx, pool, "s-mid-db", peKey); err != nil {
		t.Fatal(err)
	}
	want := []stepRow{{nil, "reducing00", 1, 100}, {nil, "reducing00", 1, 5}}
	if got := readStepRows(t, pool, "s-mid-db"); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
