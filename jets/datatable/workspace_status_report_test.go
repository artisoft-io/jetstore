package datatable

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/reportedevent"
)

// A workspace action whose status was not written is reported as an error,
// naming the workspace, the action and the status it finished with.
func TestAWorkspaceStatusNotWrittenIsReported(t *testing.T) {
	pool := widenedTestPool(t, "pipeline_execution_status", "reported_event")
	ctx := &DataTableContext{Dbpool: pool}
	action := &DataTableAction{WorkspaceName: "ws1",
		FromClauses: []FromClause{{Schema: "jetsapi", Table: "workspace_registry"}}}
	reportWorkspaceStatusNotWritten(ctx, action, "compile", "error", errors.New("connection reset"))

	var severity, message, workspace string
	if err := pool.QueryRow(context.Background(), `SELECT severity, message, details->>'workspace'
		FROM jetsapi.reported_event WHERE event_code = $1`, reportedevent.WorkspaceStatusNotWritten).
		Scan(&severity, &message, &workspace); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"compile of workspace ws1", `status "error"`, "workspace_registry", "connection reset"} {
		if !strings.Contains(message, want) {
			t.Errorf("the message does not say %q: %s", want, message)
		}
	}
	if severity != reportedevent.SeverityError || workspace != "ws1" {
		t.Errorf("the event is %s for workspace %q", severity, workspace)
	}
}
