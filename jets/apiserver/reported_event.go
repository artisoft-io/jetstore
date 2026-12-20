package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/artisoft-io/jetstore/jets/crossclient"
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

// reportCrossClientPipelines records a warning for each pipeline configuration
// that reads a process input of another client (crossclient.Report). A check
// that could not be made is reported as a start-up step gone past.
func (server *Server) reportCrossClientPipelines() {
	pool := server.dbpool
	if pool == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := crossclient.Report(ctx, pool, reportedevent.SourceApiServer)
	if err != nil {
		log.Println("Warning: the pipeline configurations were not checked for another client's process input:", err)
		server.reportStartupStep("cross_client_pipelines", err,
			"the pipeline configurations were not checked for another client's process input: %v", err)
		return
	}
	if n > 0 {
		log.Printf("Warning: %d process input(s) of pipeline configurations belong to another client; "+
			"see jetsapi.reported_event, event_code %s", n, reportedevent.PipelineReadsOtherClientInput)
	}
}
