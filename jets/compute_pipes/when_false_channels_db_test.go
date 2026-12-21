// A table whose writing operator was passed over by its when: the writer still
// runs and copies nothing, and the record says why, from the writer's result to
// the run manifest's entry.
//
// Needs JETS_TEST_DSN (any throwaway database; the tests install the tables they
// name and drop them after); skipped otherwise.
package compute_pipes

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// writeTableOnce runs a table writer over rows, on a channel closed after them,
// and returns its result.
func writeTableOnce(t *testing.T, pool *pgxpool.Pool, rows [][]any, whenFalse bool) ComputePipesResult {
	t.Helper()
	source := make(chan []any, len(rows))
	for _, r := range rows {
		source <- r
	}
	close(source)
	columns := []string{"session_id", "error_message"}
	wt := NewWriteTableSource(source, pgx.Identifier{"jetsapi", "process_errors"}, columns,
		"errors_out", "errors_out", "errors_out", make(chan struct{}), make(chan error, 4))
	wt.whenFalse = func() bool { return whenFalse }
	resultCh := make(chan ComputePipesResult, 1)
	wt.WriteTable(pool, make(chan struct{}), resultCh)
	r := <-resultCh
	if r.Err != nil {
		t.Fatalf("writing: %v", r.Err)
	}
	return r
}

func TestAWhenFalseLoadReachesTheManifest(t *testing.T) {
	pool := manifestTestPool(t, "process_errors", "pipeline_execution_channel_details")
	ctx := context.Background()
	const session = "when-false-load"

	skipped := writeTableOnce(t, pool, nil, true)
	if !skipped.WhenFalse || skipped.CopyRowCount != 0 {
		t.Fatalf("result %+v, want WhenFalse with 0 rows", skipped)
	}
	// The registry's answer is not taken on trust when rows were copied: only
	// an edge that wrote nothing can have been passed over.
	if r := writeTableOnce(t, pool, [][]any{{session, "e"}}, true); r.WhenFalse {
		t.Errorf("a writer that copied %d row(s) reports WhenFalse", r.CopyRowCount)
	}
	if r := writeTableOnce(t, pool, nil, false); r.WhenFalse {
		t.Error("an empty load whose operator ran reports WhenFalse")
	}

	skipped.OutputChannel = "skipped"
	empty := skipped
	empty.OutputChannel = "empty"
	empty.WhenFalse = false
	if err := InsertChannelExecutionDetails(pool, 1, session,
		AggregateChannelResults([]ComputePipesResult{skipped, empty})); err != nil {
		t.Fatal(err)
	}
	var stored bool
	if err := pool.QueryRow(ctx, `SELECT when_false FROM jetsapi.pipeline_execution_channel_details
		WHERE session_id = $1 AND output_channel = 'skipped'`, session).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !stored {
		t.Error("the row of the passed-over edge has when_false false")
	}

	// Two workers of one edge, one passed over and one run: the edge's count is
	// a measurement, so the edge is not when_false.
	mixed := skipped
	mixed.OutputChannel = "mixed"
	if err := InsertChannelExecutionDetails(pool, 2, session, AggregateChannelResults([]ComputePipesResult{mixed})); err != nil {
		t.Fatal(err)
	}
	mixed.WhenFalse = false
	if err := InsertChannelExecutionDetails(pool, 3, session, AggregateChannelResults([]ComputePipesResult{mixed})); err != nil {
		t.Fatal(err)
	}

	observed, err := ReadObservedChannels(ctx, pool, session)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range observed {
		if o.OutputChannel == "mixed" && (o.WhenFalse || o.SinksCount != 2) {
			t.Errorf("mixed edge %+v, want 2 sinks and not when_false: one worker ran", o)
		}
	}
	cfg := &ComputePipesConfig{OutputTables: []*TableSpec{
		{Key: "skipped", Name: "jetsapi.process_errors"},
		{Key: "empty", Name: "jetsapi.process_errors"},
	}}
	m, err := BuildRunManifest(cfg, observed, RunManifestMeta{SessionId: session, Status: "completed"})
	if err != nil {
		t.Fatal(err)
	}
	if e := m.Entries[0]; !e.WhenFalse || !e.Written || e.RecordsCount == nil || *e.RecordsCount != 0 {
		t.Errorf("skipped entry %+v, want when_false, written, 0 rows", e)
	}
	if e := m.Entries[1]; e.WhenFalse || !e.Written {
		t.Errorf("empty entry %+v, want written and not when_false", e)
	}
}

// A database whose update_db has not added when_false: the edge's row is still
// inserted, and the manifest is still read, with when_false false, rather than
// the worker losing its rows or the run its manifest.
func TestChannelDetailsWithoutTheWhenFalseColumn(t *testing.T) {
	pool := manifestTestPool(t, "pipeline_execution_channel_details")
	ctx := context.Background()
	const session = "when-false-legacy"
	if _, err := pool.Exec(ctx,
		`ALTER TABLE jetsapi.pipeline_execution_channel_details DROP COLUMN when_false`); err != nil {
		t.Fatal(err)
	}
	r := ComputePipesResult{Type: SinkDbTable, InputChannel: "skipped", OutputChannel: "skipped",
		OutputChannelSpec: "skipped", OutputLocation: "sql://jetsapi.t", WhenFalse: true}
	if err := InsertChannelExecutionDetails(pool, 1, session,
		AggregateChannelResults([]ComputePipesResult{r})); err != nil {
		t.Fatalf("the edge's row was lost for the column: %v", err)
	}
	observed, err := ReadObservedChannels(ctx, pool, session)
	if err != nil {
		t.Fatalf("the manifest's observed half cannot be read without the column: %v", err)
	}
	if len(observed) != 1 || observed[0].WhenFalse || observed[0].SinksCount != 1 {
		t.Errorf("observed %+v, want the one edge, when_false false", observed)
	}
}
