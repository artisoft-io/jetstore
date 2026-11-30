package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/purge_database/delegate"
)

// The /dataTable action preview_purge: the Session Registry tab's Preview
// Purge. Added 2026-11-30.
//
// **The scheduled purge's dry run, run here and now.** The purge Lambda runs once
// a day and writes its report to its own log, which a user without access to
// the cloud console cannot read; on the day of a deployment, the first report
// arrives the next morning. This runs the same code in this process
// (delegate.Preview, which calls the function the Lambda calls) and answers with
// the lines that run would log, synchronously, without invoking the Lambda: no
// permission to add to the apiserver's role, and no second report to read.
//
// **It never deletes.** It is a dry run whatever PURGE_DRY_RUN says, and
// delegate.Preview records nothing, not even the failure of a session it could
// not delete. The schedule is the only thing that deletes.
//
// **It reads the Lambda's settings**: RETENTION_DAYS,
// DOMAIN_TABLES_RETENTION_DAYS and AGENT_AUDIT_RETENTION_DAYS
// (delegate.SettingNames), which the stack gives this service's container from
// the same deployment variables it gives the Lambda (cdk/jetstore_one/stack,
// purgeSettingsEnvironment). Unset or invalid, the answer is 422 naming the
// variable, and nothing runs.
//
// **One at a time in this process**: a second request while one runs is
// answered 409. A preview holds the row locks of its dry run until it ends, which
// its budget bounds (delegate.PreviewRunBudget and PreviewSweepBudget); a
// scheduled run or a Delete reaching one of those rows waits that long at most.

// purgePreviewTimeout ends a preview before the HTTP server ends its answer.
const purgePreviewTimeout = datatable.ApiServerWriteTimeout - 20*time.Second

// errPurgePreviewRunning is the 409's message.
var errPurgePreviewRunning = errors.New(
	"a purge preview is already running on this server: wait for it to end, then press Preview Purge again")

// previewPurge runs the purge's dry run for requestedBy and answers with its
// report: the settings, the two cutoffs, and the lines in order.
func (server *Server) previewPurge(ctx context.Context, requestedBy string) (*map[string]any, int, error) {
	if !server.purgePreview.TryLock() {
		return nil, http.StatusConflict, errPurgePreviewRunning
	}
	defer server.purgePreview.Unlock()

	settings, err := delegate.ReadSettings(os.Getenv)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, fmt.Errorf("the purge preview cannot run: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, purgePreviewTimeout)
	defer cancel()
	report, err := delegate.Preview(ctx, server.dbpool, settings, time.Now())
	log.Printf("purge preview for %s: %d lines in %s, the dry run's row locks held as long", requestedBy,
		len(report.Lines), report.Elapsed.Round(time.Millisecond))
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Errorf("the purge preview stopped: %w", err)
	}
	lines := report.Lines
	if lines == nil {
		lines = []string{}
	}
	return &map[string]any{
		"lines":                lines,
		"retention_days":       report.RetentionDays,
		"table_data_days":      report.TableDataDays,
		"table_data_capped":    report.TableDataCapped,
		"audit_retention_days": report.AuditRetentionDays,
		"started_at":           report.Start.UTC().Format(time.RFC3339),
		"purge_from":           report.PurgeFrom.UTC().Format(time.RFC3339),
		"table_data_from":      report.TableDataFrom.UTC().Format(time.RFC3339),
		"elapsed_ms":           report.Elapsed.Milliseconds(),
	}, http.StatusOK, nil
}
