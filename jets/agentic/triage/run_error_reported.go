package triage

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/agentic/observe"
)

// ReportedEvents is what jetsapi.reported_event holds for one session: its
// rows at severity error, oldest first, and a count of its warnings, which no
// locus reads.
type ReportedEvents struct {
	Errors   []ReportedError
	Warnings int
}

// ReportedError is one row of jetsapi.reported_event at severity error.
type ReportedError struct {
	Key       int64
	Source    string
	Code      string
	Message   string
	CreatedAt time.Time
}

const reportedEventsSQL = `SELECT key, severity, source, event_code, message, created_at
  FROM jetsapi.reported_event WHERE session_id = $1
 ORDER BY created_at, key`

// ReadReportedEvents reads the session's rows of jetsapi.reported_event. The
// caller must have established that the table exists (Extent.ReportedEvent).
func ReadReportedEvents(ctx context.Context, db observe.DB, sessionId string) (*ReportedEvents, error) {
	rows, err := db.Query(ctx, reportedEventsSQL, sessionId)
	if err != nil {
		return nil, fmt.Errorf("while reading reported_event for session %q: %w", sessionId, err)
	}
	defer rows.Close()
	r := &ReportedEvents{}
	for rows.Next() {
		var e ReportedError
		var severity string
		if err := rows.Scan(&e.Key, &severity, &e.Source, &e.Code, &e.Message, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("while scanning reported_event for session %q: %w", sessionId, err)
		}
		if severity != "error" {
			r.Warnings++
			continue
		}
		r.Errors = append(r.Errors, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("while reading reported_event for session %q: %w", sessionId, err)
	}
	return r, nil
}

// reportedMessageMax bounds the first error's message in a basis: the
// message carries the error text, which may quote a statement.
const reportedMessageMax = 300

// runErrorReported is the fourteenth locus: an error JetStore reported for
// the run without failing it, a row of jetsapi.reported_event at severity
// error for the run's session. The status update that ends a run records its
// status before it registers the run's outputs and updates the pipeline
// coordinator, so a failure there leaves a completed run.
//
// Its *cannot see* is whether the error was put right since: the row stays
// until the session is deleted, and a person who registered the outputs by
// hand leaves no trace here.
func (c Classifier) runErrorReported(ev *Evidence) Finding {
	const locus = LocusRunErrorReported
	if ev.Extent == nil || !ev.Extent.ExecutionRecord {
		return c.recordUnavailable(locus)
	}
	if !ev.Extent.ReportedEvent || ev.Reported == nil {
		return notEvaluable(locus,
			"jetsapi.reported_event is not deployed on this database, so no error JetStore reported for the run "+
				"can be read; `update_db -migrateDb` is what installs it")
	}
	if ev.Header == nil {
		return notEvaluable(locus, fmt.Sprintf(
			"no pipeline_execution_status row for session %q: the errors JetStore reports for a run are written "+
				"by its status update after the header's status, so a session with no header has had none",
			ev.SessionId))
	}
	r := ev.Reported
	warnings := ""
	if r.Warnings > 0 {
		warnings = fmt.Sprintf(", and %d %s, which this locus does not read", r.Warnings, plural(r.Warnings, "warning", "warnings"))
	}
	if len(r.Errors) == 0 {
		return Finding{Locus: locus, Verdict: Absent, Basis: fmt.Sprintf(
			"jetsapi.reported_event holds no error for session %q%s", ev.SessionId, warnings)}
	}
	// The codes in the order they were first reported, with their counts.
	var codes []string
	count := map[string]int{}
	subjects := make([]string, 0, len(r.Errors))
	for _, e := range r.Errors {
		if count[e.Code] == 0 {
			codes = append(codes, e.Code)
		}
		count[e.Code]++
		subjects = append(subjects, "reported_event "+strconv.FormatInt(e.Key, 10))
	}
	byCode := make([]string, len(codes))
	for i, code := range codes {
		byCode[i] = fmt.Sprintf("%s (%d)", code, count[code])
	}
	first := r.Errors[0]
	msg := first.Message
	if r := []rune(msg); len(r) > reportedMessageMax {
		msg = string(r[:reportedMessageMax]) + "…"
	}
	n := len(r.Errors)
	basis := fmt.Sprintf(
		"jetsapi.reported_event holds %d %s for session %q, whose header reads %q: %s%s. The first, reported "+
			"by %s at %s: %s. The record cannot say whether the error was put right since: the row stays until "+
			"the session is deleted",
		n, plural(n, "error", "errors"), ev.SessionId, ev.Header.Status, strings.Join(byCode, ", "), warnings,
		first.Source, first.CreatedAt.UTC().Format(timeFmt), msg)
	return Finding{Locus: locus, Verdict: Present, Basis: basis, Subjects: subjects}
}
