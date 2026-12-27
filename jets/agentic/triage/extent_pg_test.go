package triage

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/observe"
	"github.com/jackc/pgx/v5"
)

// recordReads counts the statements that read the whole execution record: those
// for its oldest worker row, and those that match every worker row with its
// header.
type recordReads struct {
	observe.DB
	oldest, matched int
}

func (r *recordReads) count(sql string) {
	if strings.Contains(sql, "min(start_time) FROM jetsapi.pipeline_execution_details") {
		r.oldest++
	}
	if strings.Contains(sql, "WHERE NOT EXISTS") {
		r.matched++
	}
}

func (r *recordReads) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	r.count(sql)
	return r.DB.Query(ctx, sql, args...)
}

func (r *recordReads) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	r.count(sql)
	return r.DB.QueryRow(ctx, sql, args...)
}

// Triaging a run reads the record's oldest worker row once, its step baseline
// included, and matches no worker row with its header, which costs more on a
// larger record and which only the purge regime needs. A run older than the
// worker record, with no worker row of its own, is the one whose finding names
// the regime, and the regime is read for it.
func TestARunReadsTheRecordsExtentOnce(t *testing.T) {
	pool := freshDB(t, "triage_extent_once", migratedTables)
	start := now.Add(-72 * time.Hour)
	k := header(t, pool, "client2", "loader", "claims", "s-ran", "completed", start)
	workerRow(t, pool, k, "client2", "loader", "s-ran", "reducing00", 0, "completed", 5000, 5000, "", start)
	header(t, pool, "client2", "loader", "claims", "s-never", "failed", now.Add(-time.Hour))
	header(t, pool, "client2", "loader", "claims", "s-before", "failed", now.Add(-200*24*time.Hour))

	for _, c := range []struct {
		session string
		matched int
		verdict Verdict
	}{
		{"s-ran", 0, Absent},
		{"s-never", 0, Present},
		{"s-before", 1, NotEvaluable},
	} {
		db := &recordReads{DB: pool}
		ev, err := Gather(context.Background(), db, c.session, 30*24*time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if ev.Prior == nil {
			t.Errorf("%s has no step baseline, so its read of the extent was not counted", c.session)
		}
		wantOldest := 1 + c.matched
		if db.oldest != wantOldest || db.matched != c.matched {
			t.Errorf("%s: the oldest worker row read %d times and every worker row matched %d times, want %d and %d",
				c.session, db.oldest, db.matched, wantOldest, c.matched)
		}
		f := wantVerdict(t, Default().Classify(ev), LocusRunNotStarted, c.verdict)
		if named := strings.Contains(f.Basis, `regime is "header-outlives-detail"`); named != (c.matched > 0) {
			t.Errorf("%s: names the regime %v:\n%s", c.session, named, f.Basis)
		}
	}
}
