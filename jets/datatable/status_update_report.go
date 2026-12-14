package datatable

import (
	"context"
	"log"

	"github.com/artisoft-io/jetstore/jets/reportedevent"
)

// reportError logs what failed the status update and records it in
// jetsapi.reported_event: the run's status was recorded before the failure, so
// without the row nothing in the database would show it.
func (ca *StatusUpdate) reportError(sessionId, code, message string, details map[string]any) {
	ca.report(reportedevent.SeverityError, sessionId, code, message, details)
}

// reportWarning logs what the status update went on past and records it in
// jetsapi.reported_event.
func (ca *StatusUpdate) reportWarning(sessionId, code, message string, details map[string]any) {
	ca.report(reportedevent.SeverityWarning, sessionId, code, message, details)
}

func (ca *StatusUpdate) report(severity, sessionId, code, message string, details map[string]any) {
	log.Printf("%s %s: %s", sessionId, severity, message)
	reportedevent.ReportOrLog(context.Background(), ca.Dbpool, reportedevent.Event{
		Severity:  severity,
		Source:    reportedevent.SourceStatusUpdate,
		Code:      code,
		SessionId: sessionId,
		PeKey:     ca.PeKey,
		Message:   message,
		Details:   details,
	})
}
