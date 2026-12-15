package main

import (
	"context"
	"fmt"
	"time"

	"github.com/artisoft-io/jetstore/jets/reportedevent"
)

// report writes an event of the apiserver's background work to
// jetsapi.reported_event (jets/reportedevent), beside the log line its caller
// writes. Nothing is written when the database pool is gone, which a failed
// reconnection leaves; the log line is then the whole of the signal.
func (server *Server) report(severity, code string, details map[string]any, format string, args ...any) {
	pool := server.dbpool
	if pool == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	reportedevent.ReportOrLog(ctx, pool, reportedevent.Event{
		Severity: severity,
		Source:   reportedevent.SourceApiServer,
		Code:     code,
		Message:  fmt.Sprintf(format, args...),
		Details:  details,
	})
}

// reportStartupStep reports a step of the start that failed and was gone past.
func (server *Server) reportStartupStep(step string, err error, format string, args ...any) {
	server.report(reportedevent.SeverityWarning, reportedevent.StartupStepFailed,
		map[string]any{"step": step, "error": err.Error()}, format, args...)
}
