package delegate

// The purge's preview (Preview) against a real PostgreSQL: skipped unless
// JETS_TEST_DSN names one; see jets/sessionpurge/purgetest.

import (
	"bytes"
	"context"
	"errors"
	"log"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

func TestSettingNames(t *testing.T) {
	want := []string{"RETENTION_DAYS", "DOMAIN_TABLES_RETENTION_DAYS", "AGENT_AUDIT_RETENTION_DAYS"}
	if got := SettingNames(); !reflect.DeepEqual(got, want) {
		t.Errorf("SettingNames() = %v, want %v", got, want)
	}
}

// ReadSettings refuses what a run refuses, before it runs, and names the
// variable: the apiserver answers with that message.
func TestReadSettingsForThePreview(t *testing.T) {
	tests := []struct {
		what    string
		vars    map[string]string
		want    Settings
		wantErr string
	}{
		{what: "unset is off", vars: nil, wantErr: "RETENTION_DAYS is not set"},
		{what: "not a number", vars: map[string]string{"RETENTION_DAYS": "a month"}, wantErr: "RETENTION_DAYS must be"},
		{what: "zero", vars: map[string]string{"RETENTION_DAYS": "0"}, wantErr: "RETENTION_DAYS must be"},
		{what: "a bad audit retention", vars: map[string]string{"RETENTION_DAYS": "30", "AGENT_AUDIT_RETENTION_DAYS": "x"},
			wantErr: "AGENT_AUDIT_RETENTION_DAYS must be"},
		{what: "a bad table data retention", vars: map[string]string{"RETENTION_DAYS": "30",
			"DOMAIN_TABLES_RETENTION_DAYS": "-1"}, wantErr: "DOMAIN_TABLES_RETENTION_DAYS must be"},
		{what: "retention alone", vars: map[string]string{"RETENTION_DAYS": "30"},
			want: Settings{RetentionDays: 30, TableDataDays: 30}},
		{what: "every setting", vars: map[string]string{"RETENTION_DAYS": "30", "DOMAIN_TABLES_RETENTION_DAYS": "10",
			"AGENT_AUDIT_RETENTION_DAYS": "400"},
			want: Settings{RetentionDays: 30, DomainTablesRetention: "10", TableDataDays: 10, AuditRetentionDays: 400}},
		{what: "table data capped", vars: map[string]string{"RETENTION_DAYS": "30", "DOMAIN_TABLES_RETENTION_DAYS": "90"},
			want: Settings{RetentionDays: 30, DomainTablesRetention: "90", TableDataDays: 30, TableDataCapped: true}},
	}
	for _, tc := range tests {
		t.Run(tc.what, func(t *testing.T) {
			got, err := ReadSettings(func(k string) string { return tc.vars[k] })
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ReadSettings: %v, want an error containing %q", err, tc.wantErr)
				}
				if tc.vars == nil && !errors.Is(err, ErrRetentionUnset) {
					t.Errorf("unset RETENTION_DAYS gave %v, want ErrRetentionUnset", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("ReadSettings = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A preview over sessions due for deletion, one of which fails, writes nothing
// at all, records no failure, and reports the lines a dry run logs, in order,
// with PURGE_DRY_RUN set to delete.
//
// The comparison is with purgeSessions as DoPurgeSessions runs it on the same
// database, as of the same instant, read from the log as a site reads it. Two
// kinds of line are the Lambda's and not the report's, and are left out of the
// comparison: what jets/sessionpurge logs of each session it refuses or fails
// (the report names them too), and the lines of the failure recordRun records
// (datatable.RecordJobFailure's registration of its session, and recordRun's
// own), which a preview does not record. The first line differs by design: it names
// the run a preview rather than reporting PURGE_DRY_RUN.
func TestPreviewWritesNothingAndReportsWhatADryRunLogs(t *testing.T) {
	t.Setenv("PURGE_DRY_RUN", "false")
	pool := jobFailureTestDB(t)
	seedPurge(t, pool)
	purgetest.Seed(t, pool, purgetest.Session{ID: "stuck", Client: "c1", Registered: true, LastUpdate: daysAgo(40),
		DomainTables: []string{"RefuseTable"}})
	purgetest.Seed(t, pool, purgetest.Session{ID: "older", Client: "c1", Registered: true, LastUpdate: daysAgo(25),
		DomainTables: []string{"DomainA"}})
	purgetest.Exec(t, pool, `CREATE FUNCTION public.refuse() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'delete refused by test trigger'; END $$;
		CREATE TRIGGER refuse BEFORE DELETE ON public."RefuseTable" FOR EACH ROW EXECUTE FUNCTION public.refuse()`)

	settings, err := ReadSettings(func(k string) string {
		return map[string]string{"RETENTION_DAYS": "30", "DOMAIN_TABLES_RETENTION_DAYS": "20",
			"AGENT_AUDIT_RETENTION_DAYS": "90"}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	before := purgetest.RowCounts(t, pool)
	now := time.Now()
	preview, err := Preview(context.Background(), pool, settings, now)
	if err != nil {
		t.Fatalf("Preview: %v\n%s", err, strings.Join(preview.Lines, "\n"))
	}
	t.Logf("the preview ran for %s, holding its dry run's row locks", preview.Elapsed)
	if after := purgetest.RowCounts(t, pool); !reflect.DeepEqual(after, before) {
		for k := range after {
			if after[k] != before[k] {
				t.Errorf("the preview changed %s: %d rows, was %d", k, after[k], before[k])
			}
		}
	}
	if got := purgeFailures(t, pool); len(got) != 0 {
		t.Errorf("the preview recorded the purge's failure: %+v", got)
	}
	if !preview.PurgeFrom.Equal(now.AddDate(0, 0, -30)) || !preview.TableDataFrom.Equal(now.AddDate(0, 0, -20)) {
		t.Errorf("cutoffs %s and %s, want 30 and 20 days before %s", preview.PurgeFrom, preview.TableDataFrom, now)
	}

	// The dry run, as the Lambda runs it, on the same rows: it records the stuck
	// session's failure afterwards, which is why it runs second.
	var buf bytes.Buffer
	flags, out := log.Flags(), log.Writer()
	log.SetFlags(0)
	log.SetOutput(&buf)
	err = purgeSessions(context.Background(), pool, purgeConfig{RetentionDays: 30, DomainTablesRetention: "20",
		AuditRetentionDays: 90, DryRun: true, Now: now, Deadline: now.Add(runBudget)})
	log.SetFlags(flags)
	log.SetOutput(out)
	if err != nil {
		t.Fatal(err)
	}
	var logged []string
	for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		if strings.HasPrefix(line, "sessionpurge: ") || strings.HasPrefix(line, "Recorded the purge's failure") ||
			strings.HasPrefix(line, "Registered session ") {
			continue
		}
		logged = append(logged, line)
	}
	if len(purgeFailures(t, pool)) != 1 {
		t.Fatal("the dry run recorded no failure: the stuck session did not fail, and this test proves less than it says")
	}

	if len(preview.Lines) != len(logged) {
		t.Fatalf("the preview reported %d lines and the dry run logged %d:\npreview:\n%s\ndry run:\n%s",
			len(preview.Lines), len(logged), strings.Join(preview.Lines, "\n"), strings.Join(logged, "\n"))
	}
	if !strings.HasSuffix(preview.Lines[0], "(dry run, a preview from the UI: nothing is deleted)") ||
		!strings.HasSuffix(logged[0], "(dry run, PURGE_DRY_RUN is not false: nothing is deleted)") {
		t.Errorf("first lines:\n%s\n%s", preview.Lines[0], logged[0])
	}
	for i := 1; i < len(logged); i++ {
		if preview.Lines[i] != logged[i] {
			t.Errorf("line %d:\npreview: %s\ndry run: %s", i, preview.Lines[i], logged[i])
		}
	}
	// The report says what a site reads it for: the session it would delete, the
	// one it would fail, and the table data on its own clock.
	report := strings.Join(preview.Lines, "\n")
	for _, want := range []string{
		"Session purge: DRY RUN, nothing written: 2 sessions deleted",
		"failed, retried by the next run: stuck",
		"Table data purge: DRY RUN, nothing written: ",
		"Agent audit retention: DRY RUN, nothing written: ",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the preview does not report %q:\n%s", want, report)
		}
	}
}

// A preview whose run stops still returns the lines written before it, and
// records nothing.
func TestPreviewThatStopsRecordsNothing(t *testing.T) {
	pool := jobFailureTestDB(t)
	seedPurge(t, pool)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := Preview(ctx, pool, Settings{RetentionDays: 30, TableDataDays: 30}, time.Now())
	if err == nil {
		t.Fatal("a preview on a cancelled context returned no error")
	}
	if len(r.Lines) == 0 || !strings.HasPrefix(r.Lines[0], "Purging all sessions prior to ") {
		t.Errorf("lines before the stop: %q", r.Lines)
	}
	if got := purgeFailures(t, pool); len(got) != 0 {
		t.Errorf("a preview that stopped recorded %+v", got)
	}
}
