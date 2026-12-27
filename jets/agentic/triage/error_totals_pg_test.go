package triage

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/errorcode"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The totals of a run's error codes, against a real Postgres: stated when every
// worker recorded a complete count, the lower bound otherwise, and the finding is
// the same either way.

// workerTotals is one worker to plant: its error_code_counts, "" for NULL, with %s
// for the catalogue's fingerprint, and its errors_count, nil for NULL.
type workerTotals struct {
	status string
	errors any
	counts string
}

func plantTotalsRun(t *testing.T, pool *pgxpool.Pool, session, runStatus string, workers []workerTotals) {
	t.Helper()
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour)
	k := header(t, pool, "client2", "loader", "claims", session, runStatus, at)
	cat, _, err := ReadCatalogue(ctx, pool, true)
	if err != nil {
		t.Fatal(err)
	}
	for shard, w := range workers {
		workerRow(t, pool, k, "client2", "loader", session, "reducing01", shard, w.status, 1000, 1000, "", at)
		var counts any
		if w.counts != "" {
			counts = strings.ReplaceAll(w.counts, "%s", cat.Fingerprint())
		}
		if _, err := pool.Exec(ctx, `UPDATE jetsapi.pipeline_execution_details
			SET errors_count = $1, error_code_counts = $2::jsonb WHERE session_id = $3 AND shard_id = $4`,
			w.errors, counts, session, shard); err != nil {
			t.Fatal(err)
		}
	}
	// 3 stored rows of a code that reports at 2, 2 of one quiet below 5, 4 of a
	// debug code.
	plantErrors(t, pool, k, session, []codedError{
		{errorcode.OperatorJetrules, errorcode.RuleExceptionPrefix + raiseNotNumeric + ": 12.5", 3},
		{errorcode.OperatorJetrules, errorcode.RuleExceptionPrefix + raiseNotInTable + ": X9", 2},
		{errorcode.OperatorJetrules, errorcode.RuleExceptionPrefix + raiseDebug + " 17", 4},
	})
}

func TestACodesTotalIsStatedOnlyWhenEveryWorkerCountedIt(t *testing.T) {
	pool := freshDB(t, "triage_error_totals", append(slices.Clone(migratedTables), "error_code_catalogue"))
	catalogue(t, pool)
	counts := func(numeric, table, debug int) string {
		return fmt.Sprintf(`{"catalogue":"%%s","errors":%d,"codes":{"%s":%d,"%s":%d,"debug break":%d}}`,
			numeric+table+debug, raiseNotNumeric, numeric, raiseNotInTable, table, debug)
	}
	full := workerTotals{"completed", 1105, counts(1000, 100, 5)}
	more := workerTotals{"completed", 7, `{"catalogue":"%s","errors":7,"codes":{"` + raiseNotNumeric + `":7}}`}
	none := workerTotals{"completed", nil, `{"errors":0}`}
	const lower = "**Read the counts as a lower bound**"
	const total = "The errors met are totals"

	for i, c := range []struct {
		name, runStatus string
		workers         []workerTotals
		totals          []int64 // of raiseNotNumeric, raiseNotInTable, debug break
		reading         string
	}{
		{"every worker counted", "completed", []workerTotals{full, more, none}, []int64{1007, 100, 5}, total},
		{"a failed run whose workers completed", "failed", []workerTotals{full}, []int64{1000, 100, 5}, total},
		{"before the column", "completed", []workerTotals{{"completed", 1105, ""}}, nil, lower},
		{"one worker before the column", "completed", []workerTotals{full, {"completed", nil, ""}}, nil, lower},
		{"a worker that failed", "failed", []workerTotals{full, {"failed", 7, more.counts}}, nil, lower},
		{"a worker that never ended", "failed", []workerTotals{full, {"in progress", nil, ""}}, nil, lower},
		{"a run still going", "in progress", []workerTotals{full}, nil, lower},
		{"a site operator's worker", "completed", []workerTotals{full, {"completed", 0, `{"errors":0,"partial":true}`}}, nil, lower},
		{"another catalogue", "completed", []workerTotals{{"completed", 1105, strings.ReplaceAll(full.counts, "%s", "0123")}}, nil, lower},
		{"another shape", "completed", []workerTotals{{"completed", 1105, `[1]`}}, nil, lower},
		// A total below the stored rows is not one: that code alone has none.
		{"below the stored rows", "completed", []workerTotals{{"completed", 107, counts(100, 1, 6)}}, []int64{100, 0, 6},
			"**Read the counts of a code with no errors met as a lower bound**"},
		{"a code not counted", "completed", []workerTotals{more}, []int64{7, 0, 0},
			"**Read the counts of a code with no errors met as a lower bound**"},
	} {
		t.Run(c.name, func(t *testing.T) {
			session := fmt.Sprintf("s-total-%d", i)
			plantTotalsRun(t, pool, session, c.runStatus, c.workers)
			r := classify(t, pool, session, 0)
			assertAllValid(t, r)
			// The finding is what the stored rows make it, whatever the totals.
			f := wantVerdict(t, r, LocusPerRecordFailuresReported, Present)
			if c.totals == nil {
				c.totals = []int64{0, 0, 0}
			}
			for j, want := range []CodeCount{
				{Code: raiseNotNumeric, StoredRows: 3, State: CodeReports, Threshold: 2},
				{Code: raiseNotInTable, StoredRows: 2, State: CodeQuiet, Threshold: 5},
				{Code: "debug break", StoredRows: 4, State: CodeDebug},
			} {
				got, _ := codeNamed(f, want.Code)
				if got.StoredRows != want.StoredRows || got.State != want.State || got.Total != c.totals[j] ||
					(want.Threshold > 0 && got.Threshold != want.Threshold) {
					t.Errorf("%s is %+v; want %+v with total %d", want.Code, got, want, c.totals[j])
				}
				stated := fmt.Sprintf(`"%s" %d stored rows of %d errors met`, want.Code, want.StoredRows, c.totals[j])
				if strings.Contains(f.Basis, stated) != (c.totals[j] > 0) {
					t.Errorf("the basis on %q, total %d:\n%s", want.Code, c.totals[j], f.Basis)
				}
			}
			if rep := f.Reporting(); len(rep) != 1 || rep[0].Code != raiseNotNumeric {
				t.Errorf("the reporting codes are %+v, want %s alone", rep, raiseNotNumeric)
			}
			if !strings.Contains(f.Basis, c.reading) || strings.Contains(f.Basis, "lower bound") != (c.reading != total) {
				t.Errorf("the basis does not say %q:\n%s", c.reading, f.Basis)
			}
		})
	}

	// A database without the column reads as it did.
	if _, err := pool.Exec(context.Background(),
		`ALTER TABLE jetsapi.pipeline_execution_details DROP COLUMN error_code_counts`); err != nil {
		t.Fatal(err)
	}
	f := wantVerdict(t, classify(t, pool, "s-total-0", 0), LocusPerRecordFailuresReported, Present)
	if got, _ := codeNamed(f, raiseNotNumeric); got.Total != 0 || !strings.Contains(f.Basis, lower) {
		t.Errorf("without the column: %+v\n%s", got, f.Basis)
	}
}

// Every finding of a run is the same with totals and without: the verdicts, the
// subjects, the codes that report and their thresholds. Only the basis of the
// per-record locus says more.
func TestTotalsChangeNoFinding(t *testing.T) {
	pool := freshDB(t, "triage_error_totals_same", append(slices.Clone(migratedTables), "error_code_catalogue"))
	catalogue(t, pool)
	// Totals far above every threshold, the quiet and the debug codes' included.
	with := workerTotals{"completed", 3000, `{"catalogue":"%s","errors":3000,"codes":{"` + raiseNotNumeric +
		`":1000,"` + raiseNotInTable + `":1000,"debug break":1000}}`}
	plantTotalsRun(t, pool, "s-same", "completed", []workerTotals{with})
	a := classify(t, pool, "s-same", 0)
	if _, err := pool.Exec(context.Background(),
		`UPDATE jetsapi.pipeline_execution_details SET error_code_counts = NULL`); err != nil {
		t.Fatal(err)
	}
	b := classify(t, pool, "s-same", 0)
	if len(a.Findings) != len(b.Findings) {
		t.Fatalf("%d findings with totals, %d without", len(a.Findings), len(b.Findings))
	}
	stated := false
	for i := range a.Findings {
		x, y := a.Findings[i], b.Findings[i]
		for j := range x.Codes {
			stated = stated || x.Codes[j].Total == 1000
			x.Codes[j].Total = 0
		}
		if x.Locus == LocusPerRecordFailuresReported {
			if x.Basis == y.Basis {
				t.Errorf("the basis does not state the totals")
			}
			x.Basis = y.Basis
		}
		if fmt.Sprintf("%+v", x) != fmt.Sprintf("%+v", y) {
			t.Errorf("with totals\n%+v\nwithout\n%+v", x, y)
		}
	}
	if !stated {
		t.Errorf("no total was read, so the comparison says nothing")
	}
}
