package delegate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The purge's preview: the scheduled purge's dry run, run on demand by the
// apiserver for the Session Registry tab's Preview Purge, so a deployment can be
// checked the day it is made rather than the morning after, and by a user who
// cannot read the Lambda's log.
//
// **It is the purge, not a model of it.** Preview calls purgeSessions, the
// function DoPurgeSessions calls, with the same settings read from the same
// variables (SettingNames), and collects the lines a dry run logs through
// purgeConfig.Logf. Only the first line differs, which names the run a preview
// rather than reporting PURGE_DRY_RUN.
//
// **It deletes nothing, whatever PURGE_DRY_RUN says**, and records nothing: no
// failure of the purge job (recordRun), so a preview that fails a session tells
// the user who asked and nobody else. Every statement a dry run issues is a read
// or runs in a transaction it rolls back; VACUUM and the tombstone purge belong
// to a real run only.

// Preview budgets. The Lambda starts sessions for runBudget, twelve minutes; a
// preview answers an HTTP request, which the apiserver ends after
// datatable.ApiServerWriteTimeout (two minutes), so it starts sessions for
// PreviewRunBudget and incidents for PreviewSweepBudget after that. A preview
// over a backlog larger than that reports the rest as not reached before the
// deadline, as a Lambda run would over a larger one.
//
// The budgets also bound how long a preview holds the row locks of its dry run:
// a dry run deletes every session under one transaction it rolls back at the
// end (sessionpurge.ExecuteRequests), so a scheduled run or a user's Delete
// reaching one of those rows waits for the preview to end.
const (
	PreviewRunBudget   = 45 * time.Second
	PreviewSweepBudget = 15 * time.Second
)

// ErrRetentionUnset is ReadSettings' answer when RETENTION_DAYS is unset: the
// purge is off, and there is nothing to preview.
var ErrRetentionUnset = errors.New(RetentionDaysVar + " is not set: the purge is off at this installation, " +
	"and there is nothing to preview")

// Settings are the purge's settings, as ReadSettings reads them.
type Settings struct {
	// RetentionDays is RETENTION_DAYS: the days a session is kept.
	RetentionDays int
	// DomainTablesRetention is DOMAIN_TABLES_RETENTION_DAYS as set; TableDataDays
	// is what it reads as against RetentionDays, and TableDataCapped says it was
	// above it (DomainTablesRetentionDays).
	DomainTablesRetention string
	TableDataDays         int
	TableDataCapped       bool
	// AuditRetentionDays is AGENT_AUDIT_RETENTION_DAYS; 0 keeps the audit trail.
	AuditRetentionDays int
}

// ReadSettings reads the purge's settings with getenv, checked as the purge
// checks them before it does anything: ErrRetentionUnset when RETENTION_DAYS is
// unset, and an error naming every variable that does not read otherwise.
func ReadSettings(getenv func(string) string) (Settings, error) {
	retentionDays, set, retentionErr := RetentionDays(getenv(RetentionDaysVar))
	if !set {
		return Settings{}, ErrRetentionUnset
	}
	auditDays, auditErr := AuditRetentionDays(getenv(AuditRetentionDaysVar))
	s := Settings{
		RetentionDays:         retentionDays,
		DomainTablesRetention: getenv(DomainTablesRetentionVar),
		AuditRetentionDays:    auditDays,
	}
	var tableErr error
	if retentionErr == nil {
		s.TableDataDays, s.TableDataCapped, tableErr = DomainTablesRetentionDays(s.DomainTablesRetention, retentionDays)
	}
	if err := errors.Join(retentionErr, auditErr, tableErr); err != nil {
		return Settings{}, err
	}
	return s, nil
}

// PreviewReport is a preview's answer: the settings it ran with, its two
// cutoffs, and the lines a dry run logs, in order.
type PreviewReport struct {
	Settings
	// Start is the run's start, from which every age is counted.
	Start time.Time
	// PurgeFrom is RETENTION_DAYS before Start, and TableDataFrom the table
	// data's cutoff, DOMAIN_TABLES_RETENTION_DAYS before it.
	PurgeFrom, TableDataFrom time.Time
	Lines                    []string
	// Elapsed is how long the preview ran, which bounds how long it held the row
	// locks of its dry run.
	Elapsed time.Duration
}

// Preview runs the purge's dry run as of start, with s, and returns its report.
// It writes nothing and records nothing. An error is what stopped the run
// before it finished; the report then holds the lines written before it.
func Preview(ctx context.Context, dbpool *pgxpool.Pool, s Settings, start time.Time) (PreviewReport, error) {
	r := PreviewReport{
		Settings:      s,
		Start:         start,
		PurgeFrom:     start.AddDate(0, 0, -s.RetentionDays),
		TableDataFrom: start.AddDate(0, 0, -s.TableDataDays),
	}
	cfg := purgeConfig{
		RetentionDays:         s.RetentionDays,
		DomainTablesRetention: s.DomainTablesRetention,
		AuditRetentionDays:    s.AuditRetentionDays,
		DryRun:                true,
		Preview:               true,
		Now:                   start,
		Deadline:              start.Add(PreviewRunBudget),
		SweepDeadline:         start.Add(PreviewRunBudget + PreviewSweepBudget),
		Logf: func(format string, args ...any) {
			r.Lines = append(r.Lines, strings.TrimSuffix(fmt.Sprintf(format, args...), "\n"))
		},
	}
	began := time.Now()
	err := purgeSessions(ctx, dbpool, cfg)
	r.Elapsed = time.Since(began)
	return r, err
}
