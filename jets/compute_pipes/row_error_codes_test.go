package compute_pipes

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/artisoft-io/jetstore/jets/errorcode"
)

// Tests for error_code_counts, a node's errors by code. Each operator's own are
// beside its errors_count tests.

func jetrulesRows(prefixes ...string) []errorcode.Entry {
	var rows []errorcode.Entry
	for _, p := range prefixes {
		rows = append(rows, errorcode.Entry{OperatorType: "jetrules", MatchPrefix: p, Source: errorcode.SourceRules})
	}
	return rows
}

// An error gets the code its row gets: the longest of overlapping prefixes, the
// uncatalogued code when none matches, and, on a channel that does not carry
// operator_type, the code read without it.
func TestCodeTotalsUseTheRowsOwnCode(t *testing.T) {
	catalogue := errorcode.NewCatalogue(append(jetrulesRows("error ", "error code not found"),
		errorcode.Entry{OperatorType: "render", MatchPrefix: "odd", Code: "render odd"}))
	counts := &RowErrorCounts{}
	counts.codes.catalogue.Store(catalogue)
	ctx := &BuilderContext{chResults: &ChannelResults{RowErrors: counts}}
	channel := func(columns ...string) *OutputChannel {
		return &OutputChannel{Name: "e", Columns: columnPositions(columns)}
	}
	with, without := channel("error_message", "operator_type"), channel("error_message")
	want := map[string]int64{}
	for i, e := range []struct {
		ch           *OutputChannel
		op, msg, row string // row is the operator type the stored row has
		code         string
	}{
		{with, "jetrules", "jets:exception caught: error code not found: 12", "jetrules", "error code not found"},
		{with, "jetrules", "jets:exception caught: error code not found: 13", "jetrules", "error code not found"},
		{with, "jetrules", "jets:exception caught: error other 14", "jetrules", "error"},
		{without, "jetrules", "jets:exception caught: error other 15", "", "error"},
		{nil, "jetrules", "jets:exception caught: error other 16", "jetrules", "error"},
		{with, "jetrules", "jets:exception caught: new 17", "jetrules", "jetrules: uncatalogued"},
		{with, "jetrules", "odd 18", "jetrules", "jetrules: uncatalogued"},
		{without, "jetrules", "odd 19", "", "render odd"},
		{without, "jetrules", "new 20", "", "unknown_operator: uncatalogued"},
	} {
		ctx.countRowError(e.ch, e.op, e.msg)
		if got := catalogue.Match(e.row, e.msg).Code(); got != e.code {
			t.Errorf("error %d: a reader gives the row %q, want %q", i, got, e.code)
		}
		want[e.code]++
	}
	CheckCodeTotalsForTest(t, counts, want)
	totals, _ := counts.CodeTotals()
	if totals.Errors != 9 || totals.Catalogue != catalogue.Fingerprint() {
		t.Errorf("the totals are %+v", totals)
	}
	// No message, and so no value, is in what is stored.
	doc, _ := json.Marshal(totals)
	for _, value := range []string{"12", "13", "14", "17", "19"} {
		if strings.Contains(strings.ReplaceAll(string(doc), totals.Catalogue, ""), value) {
			t.Errorf("the counts hold a message's value %s: %s", value, doc)
		}
	}
}

// Pool workers count at once. Run it with -race. Past the bound on codes the
// counts are partial, whatever the number of errors.
func TestCodeTotalsConcurrentAndBounded(t *testing.T) {
	count := func(nbrCodes int) (errorcode.Totals, bool) {
		var prefixes []string
		for i := range nbrCodes {
			prefixes = append(prefixes, fmt.Sprintf("code %03d:", i))
		}
		counts := &RowErrorCounts{}
		counts.codes.catalogue.Store(errorcode.NewCatalogue(jetrulesRows(prefixes...)))
		ctx := &BuilderContext{chResults: &ChannelResults{RowErrors: counts}}
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for i := range 5 * nbrCodes {
					ctx.countRowError(nil, "jetrules", fmt.Sprintf("code %03d: %d", i%nbrCodes, i))
				}
			})
		}
		wg.Wait()
		return counts.CodeTotals()
	}
	totals, ok := count(maxErrorCodesPerNode)
	if !ok || totals.Partial || len(totals.Codes) != maxErrorCodesPerNode {
		t.Fatalf("%d codes, partial %v, %v", len(totals.Codes), totals.Partial, ok)
	}
	for code, n := range totals.Codes {
		if n != 40 {
			t.Errorf("%s has %d errors, want 40", code, n)
		}
	}
	totals, ok = count(maxErrorCodesPerNode + 1)
	if !ok || !totals.Partial || len(totals.Codes) != maxErrorCodesPerNode || totals.Errors != 40*(maxErrorCodesPerNode+1) {
		t.Errorf("past the bound: %d codes, %d errors, partial %v, %v", len(totals.Codes), totals.Errors, totals.Partial, ok)
	}
}

// A node writes its counts by code over a real table, read with the catalogue of
// the database it runs on; one that met no error says so; one that could not read
// the catalogue writes none, and none of it is an error of the node.
func TestRecordErrorCodeCountsOverAWorkerRow(t *testing.T) {
	pool := manifestTestPool(t, "pipeline_execution_details", "error_code_catalogue")
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO jetsapi.error_code_catalogue (operator_type, match_prefix, kind, source, source_ref)
		VALUES ('jetrules', 'error a', 'error', 'rules', 'x.jr')`); err != nil {
		t.Fatal(err)
	}
	stored := func(counts *RowErrorCounts) string {
		t.Helper()
		var key int
		var doc string
		if err := pool.QueryRow(ctx, `INSERT INTO jetsapi.pipeline_execution_details
			(pipeline_config_key, pipeline_execution_status_key, client, process_name,
			 main_input_session_id, session_id, source_period_key, shard_id, status, user_email)
			VALUES (1, 1, 'acme', 'myprocess', 's1', 's1', 1, 0, 'completed', 'x@y.z') RETURNING key`).Scan(&key); err != nil {
			t.Fatal(err)
		}
		if err := RecordErrorCodeCounts(ctx, pool, key, counts); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT coalesce(error_code_counts::text, 'NULL')
			FROM jetsapi.pipeline_execution_details WHERE key = $1`, key).Scan(&doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	node := func() *BuilderContext {
		return &BuilderContext{dbpool: pool, chResults: &ChannelResults{RowErrors: &RowErrorCounts{}}}
	}
	b := node()
	b.reportsRowErrors()
	for range 45 {
		b.countRowError(nil, "jetrules", "jets:exception caught: error a: 7")
	}
	var totals errorcode.Totals
	if err := json.Unmarshal([]byte(stored(b.chResults.RowErrors)), &totals); err != nil {
		t.Fatal(err)
	}
	if totals.Errors != 45 || totals.Partial || totals.Codes["error a"] != 45 || len(totals.Codes) != 1 || totals.Catalogue == "" {
		t.Errorf("stored %+v, want 45 errors of 'error a'", totals)
	}
	if got := stored(node().chResults.RowErrors); got != `{"errors": 0}` {
		t.Errorf("a node with no operator that reports errors stored %s", got)
	}
	noCatalogue := node()
	noCatalogue.countRowError(nil, "jetrules", "boom")
	if got := stored(noCatalogue.chResults.RowErrors); got != "NULL" {
		t.Errorf("a node that read no catalogue stored %s, want NULL", got)
	}

	// Without the table every message is uncatalogued, as it is to a reader.
	if _, err := pool.Exec(ctx, `DROP TABLE jetsapi.error_code_catalogue`); err != nil {
		t.Fatal(err)
	}
	b = node()
	b.reportsRowErrors()
	b.countRowError(nil, "jetrules", "jets:exception caught: error a: 7")
	CheckCodeTotalsForTest(t, b.chResults.RowErrors, map[string]int64{"jetrules: uncatalogued": 1})

	// Without the column the update fails, which its caller logs.
	if _, err := pool.Exec(ctx, `ALTER TABLE jetsapi.pipeline_execution_details DROP COLUMN error_code_counts`); err != nil {
		t.Fatal(err)
	}
	if err := RecordErrorCodeCounts(ctx, pool, 1, b.chResults.RowErrors); err == nil {
		t.Errorf("no error without the column")
	}
	if !functionCalls(t, "actions_process_file.go", "ProcessFilesAndReportStatus", "RecordErrorCodeCounts") {
		t.Errorf("ProcessFilesAndReportStatus does not record the node's counts by code")
	}
	if none := (*RowErrorCounts)(nil); !slices.Equal([]error{RecordErrorCodeCounts(ctx, failingExecer{}, 7, none)}, []error{nil}) {
		t.Errorf("a node with no counts wrote")
	}
}

// BenchmarkCountRowError is what an error past max_error_count costs, with a
// catalogue of 150 rows, over the workers of a pool.
func BenchmarkCountRowError(b *testing.B) {
	var prefixes []string
	for i := range 150 {
		prefixes = append(prefixes, fmt.Sprintf("error thing %d not found", i))
	}
	counts := &RowErrorCounts{}
	counts.codes.catalogue.Store(errorcode.NewCatalogue(jetrulesRows(prefixes...)))
	ctx := &BuilderContext{chResults: &ChannelResults{RowErrors: counts}}
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			ctx.countRowError(nil, "jetrules", "jets:exception caught: error thing 77 not found: 123")
		}
	})
}
