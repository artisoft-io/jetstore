package main

import (
	"context"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/reportedevent"
	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"go.uber.org/zap"
)

// A run of the user deletions that cannot read its queue is reported, as an
// error from the apiserver, beside its log line; and report writes nothing,
// and does not panic, when the pool is gone.
func TestUserDeletionsThatFailAreReported(t *testing.T) {
	pool := purgetest.DB(t, "apiserver_reported_event")
	purgetest.Exec(t, pool, `DROP TABLE jetsapi.session_deletion`)
	server := &Server{dbpool: pool, AuditLogger: zap.NewNop()}
	server.executeUserDeletions()

	var severity, source, message string
	if err := pool.QueryRow(context.Background(), `SELECT severity, source, message FROM jetsapi.reported_event
		WHERE event_code = $1`, reportedevent.SessionDeletionsFailed).Scan(&severity, &source, &message); err != nil {
		t.Fatalf("no %s event: %v", reportedevent.SessionDeletionsFailed, err)
	}
	if severity != reportedevent.SeverityError || source != reportedevent.SourceApiServer ||
		!strings.Contains(message, "session_deletion") {
		t.Errorf("the event is %s from %s: %s", severity, source, message)
	}

	server.reportStartupStep("sync_workspace_files", context.DeadlineExceeded, "the sync of %s failed", "ws")
	var details string
	if err := pool.QueryRow(context.Background(), `SELECT details->>'step' FROM jetsapi.reported_event
		WHERE event_code = $1`, reportedevent.StartupStepFailed).Scan(&details); err != nil || details != "sync_workspace_files" {
		t.Errorf("the start-up step event names step %q (%v)", details, err)
	}

	(&Server{}).report(reportedevent.SeverityError, reportedevent.SecretRotationFailed, nil, "no pool")
}
