package reportedevent

// The writer against a scratch database. Needs JETS_TEST_DSN, and is skipped
// otherwise (jets/sessionpurge/purgetest).

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

func TestReport(t *testing.T) {
	pool := purgetest.DB(t, "reportedevent_test")
	ctx := context.Background()
	var peKey int
	if err := pool.QueryRow(ctx, `INSERT INTO jetsapi.pipeline_execution_status
		(pipeline_config_key, client, process_name, main_object_type, session_id, source_period_key, status, user_email)
		VALUES (1, 'acme', 'p', 'ot', 's1', 1, 'completed', 'system') RETURNING key`).Scan(&peKey); err != nil {
		t.Fatal(err)
	}

	// A run's event: the client is read from its run.
	if err := Report(ctx, pool, Event{Severity: SeverityError, Source: SourceStatusUpdate, Code: OutputRegistrationFailed,
		SessionId: "s1", PeKey: peKey, Message: "refused", Details: map[string]any{"table": "t"}}); err != nil {
		t.Fatal(err)
	}
	// An event with no run.
	if err := Report(ctx, pool, Event{Severity: SeverityWarning, Source: SourceMigrateDb, Code: CheckConstraintNotValid,
		Message: "not valid"}); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, `SELECT severity, source, event_code, coalesce(client, '-'), coalesce(session_id, '-'),
		coalesce(pipeline_execution_status_key, 0), message, coalesce(details->>'table', '-')
		FROM jetsapi.reported_event ORDER BY key`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var sev, src, code, client, session, msg, table string
		var key int
		if err := rows.Scan(&sev, &src, &code, &client, &session, &key, &msg, &table); err != nil {
			t.Fatal(err)
		}
		got = append(got, strings.Join([]string{sev, src, code, client, session, msg, table}, " ")+
			map[bool]string{true: " run", false: " no run"}[key == peKey])
	}
	want := []string{
		"error status_update output_registration_failed acme s1 refused t run",
		"warning migratedb check_constraint_not_valid - - not valid - no run",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Refused before the database: a severity outside the two, a missing code.
	for _, e := range []Event{
		{Severity: "info", Source: "s", Code: "c", Message: "m"},
		{Severity: SeverityWarning, Source: "s", Message: "m"},
	} {
		if err := Report(ctx, pool, e); err == nil {
			t.Errorf("%+v was written", e)
		}
	}

	// Without the table, ReportOrLog logs and goes on.
	if _, err := pool.Exec(ctx, `DROP TABLE jetsapi.reported_event`); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	ReportOrLog(ctx, pool, Event{Severity: SeverityWarning, Source: "s", Code: "c", SessionId: "s2", Message: "lost"})
	if !strings.Contains(logged.String(), "while writing reported event c") || !strings.Contains(logged.String(), "lost") {
		t.Errorf("the log: %s", logged.String())
	}
}
