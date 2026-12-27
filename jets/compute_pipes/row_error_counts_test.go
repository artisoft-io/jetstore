package compute_pipes

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/artisoft-io/jetstore/jets/compute_pipes/pipesmodel"
	"github.com/artisoft-io/jetstore/jets/errorcode"
)

// Tests for errors_count, the errors a node's operators met. render, the
// inference operators and jetrules are covered where their tests are, and the
// roll-up to the step in jets/datatable.

func checkErrorsCount(t *testing.T, counts *RowErrorCounts, want int64) {
	t.Helper()
	if got, ok := counts.Errors(); !ok || got != want {
		t.Errorf("errors_count is %d (reported: %v), want %d", got, ok, want)
	}
}

// Two map_record steps of a node, on goroutines of their own as two pipes are:
// every error counts, the ones past max_error_count included, and so does an
// error channel's absence.
func TestErrorsCountSumsTheNodesOperators(t *testing.T) {
	ctx := &BuilderContext{done: make(chan struct{}), chResults: &ChannelResults{RowErrors: countsByFixedCode()}}
	if _, ok := ctx.chResults.RowErrors.Errors(); ok {
		t.Errorf("a node with no operator that reports errors has a count")
	}
	columns := []string{"amt"}
	const records = 200
	var wg sync.WaitGroup
	for step := range 2 {
		source := &InputChannel{Name: "in", Columns: columnPositions(columns), Config: &ChannelSpec{Name: "in", Columns: columns}}
		out := make(chan []any, records)
		outputCh := &OutputChannel{Name: "out", Channel: out, Columns: columnPositions(columns),
			Config: &ChannelSpec{Name: "out", Columns: columns}}
		pipe, err := ctx.NewMapRecordTransformationPipe(source, outputCh, &TransformationSpec{Type: "map_record", NewRecord: true,
			MapRecordConfig: &MapRecordSpec{MaxErrorCount: 3},
			Columns:         []TransformationColumnSpec{mapColumnSpec("amt", "amt", &MapExpression{RdfType: "double"})}})
		if err != nil {
			t.Fatal(err)
		}
		if step == 0 {
			checkErrorsCount(t, ctx.chResults.RowErrors, 0)
		}
		wg.Go(func() {
			for i := range records {
				record := []any{"1"}
				if i%2 == 0 {
					record[0] = "abc"
				}
				if err := pipe.Apply(&record); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	checkErrorsCount(t, ctx.chResults.RowErrors, records)
	CheckCodeTotalsForTest(t, ctx.chResults.RowErrors, map[string]int64{errorcode.CodeCastToRdfType: records})
}

// A site operator's step has a count when it names an error channel, and each
// ReportError adds to it.
func TestErrorsCountOfASiteOperator(t *testing.T) {
	for _, withChannel := range []bool{true, false} {
		rig := newSiteTestRig(t).withOperators(map[string]SiteOperatorFactory{
			"site_double": func(env pipesmodel.OperatorEnv, args *pipesmodel.OperatorArgs) (pipesmodel.PipeTransformationEvaluator, error) {
				return newDoublingOperator(env, args)
			}})
		rig.ctx.chResults = &ChannelResults{RowErrors: countsByFixedCode()}
		spec := &TransformationSpec{Type: "site_double", SiteConfig: &SiteOperatorSpec{}}
		if withChannel {
			spec.SiteConfig.ErrorChannel = &OutputChannelConfig{Name: "rows.errors", SpecName: "rows"}
		}
		if _, _, err := rig.ctx.buildSiteOperator(rig.source, rig.out, spec); err != nil {
			t.Fatal(err)
		}
		if _, ok := rig.ctx.chResults.RowErrors.Errors(); ok != withChannel {
			t.Errorf("error channel %v: the node has a count: %v", withChannel, ok)
		}
		// It applies max_error_count itself, so no count by code is complete on its
		// node, before it reports an error as after.
		for range 2 {
			doc := &recordingExecer{}
			if err := RecordErrorCodeCounts(context.Background(), doc, 7, rig.ctx.chResults.RowErrors); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(fmt.Sprint(doc.args), `"partial":true`) {
				t.Errorf("a node with a site operator writes %v, want a partial count", doc.args)
			}
			rig.ctx.countRowError(nil, "map_record", "boom")
		}
		rig.ctx.chResults.RowErrors.errors.Store(0)
		env := operatorEnv{ctx: rig.ctx, operatorType: "site_double"}
		env.ReportError(nil, RowLevelError{ErrorMessage: "boom"})
		checkErrorsCount(t, rig.ctx.chResults.RowErrors, 1)
	}
}

// A node whose operators report no error writes nothing, so its row keeps NULL;
// one whose operators do writes the count, 0 included.
func TestRecordRowErrorCounts(t *testing.T) {
	for _, none := range []*RowErrorCounts{nil, {}} {
		if err := RecordRowErrorCounts(context.Background(), failingExecer{}, 7, none); err != nil {
			t.Errorf("a node with no count wrote: %v", err)
		}
	}
	counts := &RowErrorCounts{}
	ctx := &BuilderContext{chResults: &ChannelResults{RowErrors: counts}}
	ctx.reportsRowErrors()
	record := func(errors, rejected any) {
		t.Helper()
		rec := &recordingExecer{}
		if err := RecordRowErrorCounts(context.Background(), rec, 7, counts); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rec.sql, "errors_count") || fmt.Sprint(rec.args) != fmt.Sprint([]any{errors, rejected, 7}) {
			t.Errorf("RecordRowErrorCounts wrote %q with %v", rec.sql, rec.args)
		}
	}
	record(0, sql.NullInt64{})
	ctx.countRowError(nil, "map_record", "boom")
	record(1, sql.NullInt64{})
	// A node that runs rules has a count of rejected records too, 0 included.
	ctx.rejectsRecords()
	record(1, sql.NullInt64{Valid: true})
	ctx.countRejectedRecord()
	record(1, sql.NullInt64{Int64: 1, Valid: true})
	if err := RecordRowErrorCounts(context.Background(), failingExecer{}, 7, counts); err == nil {
		t.Errorf("a failed update returned no error")
	}
}

// The node writes its count to its own worker row, over a real table.
func TestRecordRowErrorCountsOverAWorkerRow(t *testing.T) {
	pool := manifestTestPool(t, "pipeline_execution_details")
	insert := func() (key int) {
		if err := pool.QueryRow(context.Background(), `INSERT INTO jetsapi.pipeline_execution_details
			(pipeline_config_key, pipeline_execution_status_key, client, process_name,
			 main_input_session_id, session_id, source_period_key, shard_id, status, user_email)
			VALUES (1, 1, 'acme', 'myprocess', 's1', 's1', 1, 0, 'completed', 'x@y.z') RETURNING key`).Scan(&key); err != nil {
			t.Fatal(err)
		}
		return key
	}
	key, other := insert(), insert()
	counts := &RowErrorCounts{}
	ctx := &BuilderContext{chResults: &ChannelResults{RowErrors: counts}}
	for range 45 {
		ctx.countRowError(nil, "map_record", "boom")
	}
	for range 3 {
		ctx.countRejectedRecord()
	}
	if err := RecordRowErrorCounts(context.Background(), pool, key, counts); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[int]string{key: "45, 3", other: "NULL, NULL"} {
		var got string
		if err := pool.QueryRow(context.Background(), `SELECT coalesce(errors_count::text, 'NULL') || ', ' || coalesce(rejected_records_count::text, 'NULL')
			FROM jetsapi.pipeline_execution_details WHERE key = $1`, k).Scan(&got); err != nil || got != want {
			t.Errorf("errors_count, rejected_records_count are %s (%v), want %s", got, err, want)
		}
	}
	if !functionCalls(t, "actions_process_file.go", "ProcessFilesAndReportStatus", "RecordRowErrorCounts") {
		t.Errorf("ProcessFilesAndReportStatus does not record the node's count")
	}
}
