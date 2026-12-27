package shadow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/agentic/audit"
	"github.com/artisoft-io/jetstore/jets/agentic/runcondition"
	"github.com/artisoft-io/jetstore/jets/agentic/triage"
	"github.com/artisoft-io/jetstore/jets/errorcode"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A run's error totals reach its incident and its stored verdicts, and change
// neither which incidents are raised nor which runs they stand for.
func TestErrorTotalsReachTheIncidentAndChangeNoCondition(t *testing.T) {
	ctx := context.Background()
	pr := triage.LocusPerRecordFailuresReported
	// Three runs: the code reports, is quiet with a total far above its
	// threshold of 3, and reports again.
	runs := []struct{ stored, total int }{{4, 400}, {1, 900}, {3, 3}}
	outcome := func(name string, totals bool) (incidents []string, verdicts string, pool *pgxpool.Pool) {
		pool = runConditionDB(t, name)
		// A database installed before the column gets it from the migration.
		if _, err := pool.Exec(ctx, `ALTER TABLE jetsapi.run_finding DROP COLUMN total_errors`); err != nil {
			t.Fatal(err)
		}
		if err := audit.InstallSchema(ctx, pool); err != nil {
			t.Fatal(err)
		}
		cat, _, err := triage.ReadCatalogue(ctx, pool, true)
		if err != nil {
			t.Fatal(err)
		}
		w := testWriter()
		for i, r := range runs {
			session := fmt.Sprintf("run-%02d", i+1)
			plantRun(t, pool, session, float64(i), false, r.stored, 0)
			if totals {
				if _, err := pool.Exec(ctx, `UPDATE jetsapi.pipeline_execution_details
					SET errors_count = $1, error_code_counts = $2::jsonb WHERE session_id = $3`, r.total,
					fmt.Sprintf(`{"catalogue":%q,"errors":%d,"codes":{%q:%d}}`, cat.Fingerprint(), r.total,
						errorcode.DefaultCode(codeAmount), r.total), session); err != nil {
					t.Fatal(err)
				}
			}
			run(t, pool, &w, session)
		}
		rows, err := pool.Query(ctx, `SELECT session_id || ' ' || locus || ' ' || error_code || ' ' || verdict || ' ' ||
			coalesce(stored_rows::text, '-') FROM jetsapi.run_finding ORDER BY 1`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			verdicts += s + "\n"
		}
		return incidentsAt(t, pool, pr, errorcode.DefaultCode(codeAmount)), verdicts, pool
	}
	with, withVerdicts, pool := outcome("shadow_totals_with", true)
	without, withoutVerdicts, _ := outcome("shadow_totals_without", false)
	if len(with) != 1 || !slices.Equal(with, without) || withVerdicts != withoutVerdicts {
		t.Fatalf("with totals: incidents %v, verdicts\n%s\nwithout: %v\n%s", with, withVerdicts, without, withoutVerdicts)
	}
	if b := basisOf(t, pool, with[0]); !strings.Contains(b, "4 stored rows of 400 errors met") || strings.Contains(b, "lower bound") {
		t.Errorf("the incident does not state the total:\n%s", b)
	}
	var got string
	if err := pool.QueryRow(ctx, `SELECT string_agg(verdict || ' ' || total_errors, ', ' ORDER BY session_id)
		FROM jetsapi.run_finding WHERE locus = $1 AND error_code <> ''`, pr).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("%[1]s 400, %[2]s 900, %[1]s 3", runcondition.VerdictPresent, runcondition.VerdictQuiet); got != want {
		t.Errorf("the stored verdicts and totals are %q, want %q", got, want)
	}
}
