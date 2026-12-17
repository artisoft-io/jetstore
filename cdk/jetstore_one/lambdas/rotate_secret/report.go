package main

// A failed step recorded in the database, for each of the four secrets and at
// every step, twice:
//
//   - as a failed job (datatable.RecordJobFailure, job rotate_secret, no
//     client): one failed pipeline_execution_status row under a session of its
//     own. This is what the agent layer reads: shadow triage raises an
//     incident at its job_failed locus, one per condition however many times
//     the step fails, and the row shows on Pipeline Status. Since 2026-12-17
//     (JM-814);
//   - as a row of jetsapi.reported_event (jets/reportedevent), source
//     rotate_secret, code secret_rotation_step_failed, with the particulars as
//     JSON, under the job's session when the job was recorded. On a job's
//     session triage reads job_failed only, so the event raises no second
//     incident; it is there for a query, and is deleted with the session.
//
// Until 2026-12-17 a failed rotation was in the Lambda's log and in Secrets
// Manager's rotation status only, and the database secret's rotation failed
// every week from at least September to December without anyone reading
// either.
//
// Both are written with the database secret's current value or, when the
// database secret is the one rotating, its pending value: a failed rotation
// may have left either one as the working password. When neither logs in the
// log line is the whole of the signal. Neither ever changes what the step
// returns, so Secrets Manager still records the failure and tries again, and
// one that is not written is logged and does not stop the other.
//
// No secret value is recorded or logged: every value the invocation read is
// replaced by [redacted] in the message, the details, the job's failure
// details and the error returned.

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/reportedevent"
)

// reportTimeout bounds writing the report, which may log in twice and then
// writes the job's failure and the event.
const reportTimeout = 45 * time.Second

const redacted = "[redacted]"

// remember keeps a secret value so that redact removes it, with the password
// of a database secret's value, as it is and as a connection string escapes
// it.
func (r *rotation) remember(value string) {
	if value == "" {
		return
	}
	r.values = append(r.values, value)
	if creds, err := parseDbCredentials(value); err == nil {
		r.values = append(r.values, creds.Password, url.QueryEscape(creds.Password),
			url.PathEscape(creds.Password), url.UserPassword(creds.Username, creds.Password).String())
	}
}

// redact replaces in s every secret value the invocation read, the longest
// first so that a value containing another is replaced whole.
func (r *rotation) redact(s string) string {
	values := make([]string, 0, len(r.values))
	for _, v := range r.values {
		if v != "" {
			values = append(values, v)
		}
	}
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	for _, v := range values {
		s = strings.ReplaceAll(s, v, redacted)
	}
	return s
}

// secretName is the secret's name, from the event's ARN without its region
// and account; the id as it is when it is not an ARN.
func secretName(secretId string) string {
	if i := strings.Index(secretId, ":secret:"); i >= 0 {
		return secretId[i+len(":secret:"):]
	}
	return secretId
}

// reportedEvent is the row reporting stepErr.
func (r *rotation) reportedEvent(stepErr error) reportedevent.Event {
	name := secretName(r.event.SecretId)
	errText := r.redact(strings.ReplaceAll(stepErr.Error(), r.event.SecretId, name))
	details := map[string]any{
		"secret_role": r.role,
		"secret_name": name,
		"step":        r.event.Step,
		"version_id":  r.event.ClientRequestToken,
		"error":       errText,
		"revert":      "not_attempted",
	}
	if r.revert != "" {
		details["revert"] = r.revert
	}
	if r.revertErr != nil {
		details["revert_error"] = r.redact(strings.ReplaceAll(r.revertErr.Error(), r.event.SecretId, name))
	}
	return reportedevent.Event{
		Severity: reportedevent.SeverityError,
		Source:   reportedevent.SourceRotateSecret,
		Code:     reportedevent.SecretRotationStepFailed,
		Message: fmt.Sprintf("the rotation of the %s secret %s failed at step %s: %s",
			r.role, name, r.event.Step, errText),
		Details: details,
	}
}

// jobFailure is the failed job recording e, the event reportedEvent made of
// the step's error: its message, the secret's role and version, and how the
// database password's revert ended when one was tried. Every part is redacted.
func (r *rotation) jobFailure(e reportedevent.Event) datatable.JobFailure {
	lines := []string{e.Message,
		fmt.Sprintf("secret role %s, version %s", r.role, r.event.ClientRequestToken)}
	if r.revert != "" {
		lines = append(lines, "the database password's revert: "+r.revert)
	}
	if revertErr, ok := e.Details["revert_error"].(string); ok {
		lines = append(lines, "the revert failed: "+revertErr)
	}
	return datatable.JobFailure{
		Job:     datatable.JobRotateSecret,
		Details: r.redact(strings.Join(lines, "\n")),
	}
}

// report records the failure of the step, as a failed job and as a reported
// event under the job's session, with the first database credential that
// logs in: the current value of the database secret, then the pending one
// when the database secret is rotating.
func (r *rotation) report(ctx context.Context, stepErr error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reportTimeout)
	defer cancel()
	var candidates []string
	var reasons []string
	if v, err := r.currentValue(jetsDnsSecret); err == nil {
		candidates = append(candidates, v)
	} else {
		reasons = append(reasons, fmt.Sprintf("reading the current database secret: %v", err))
	}
	if r.role == roleDatabase {
		if v, err := r.value(r.event.SecretId, "AWSPENDING"); err == nil {
			candidates = append(candidates, v)
		} else {
			reasons = append(reasons, fmt.Sprintf("reading the pending database secret: %v", err))
		}
	}
	for _, credentials := range candidates {
		pool, err := connect(ctx, credentials)
		if err != nil {
			reasons = append(reasons, err.Error())
			continue
		}
		e := r.reportedEvent(stepErr)
		sessionId, err := datatable.RecordJobFailure(ctx, pool, r.jobFailure(e))
		if err != nil {
			log.Printf("The failure was not recorded as a failed job: %s", r.redact(err.Error()))
		} else {
			log.Printf("Recorded the failure as a failed job under session %s", sessionId)
			e.SessionId = sessionId
		}
		reportedevent.ReportOrLog(ctx, pool, e)
		pool.Close()
		return
	}
	log.Printf("The failure was not recorded in the database, no database credential logs in: %s",
		r.redact(strings.Join(reasons, "; ")))
}
