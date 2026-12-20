package datatable

// The hub's allowed list saved against its workspace (allowed.InWorkspace,
// the seventeenth row's inWorkspace check).

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/artisoft-io/jetstore/jets/hub/control/allowed"
	"github.com/artisoft-io/jetstore/jets/runbook"
	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

// A save into a workspace refuses a named runbook that does not exist, and
// carries a warning for a step that would run unattended if the hub control
// role were widened; a list of runbooks that need nothing more saves clean.
func TestHubAllowedRequestsReadsTheRunbooksItNames(t *testing.T) {
	ws := fstest.MapFS{
		"runbooks/health.rb.json": {Data: []byte(`{"format": 1, "runbook": "health",
			"steps": [{"id": "count", "type": "query"}, {"id": "fix", "type": "ddl"}]}`)},
		"runbooks/loader.rb.json": {Data: []byte(`{"format": 1, "runbook": "loader",
			"steps": [{"id": "pending", "type": "start_pending"}]}`)},
	}
	warnings, err := checkWorkspaceFileIn(allowed.FileName, `{"runbooks": ["health"]}`, ws)
	if err != nil || len(warnings) != 0 {
		t.Fatalf("health: %v %v", warnings, err)
	}
	warnings, err = checkWorkspaceFileIn(allowed.FileName, `{"runbooks": ["health", "loader"]}`, ws)
	if err != nil || len(warnings) != 1 || warnings[0].Severity != wsvalidate.Warning ||
		!strings.Contains(warnings[0].Message, "runbook loader, step pending (start_pending)") ||
		!strings.Contains(warnings[0].Message, "run_pipelines") {
		t.Fatalf("loader: %v %v", warnings, err)
	}
	if _, err = checkWorkspaceFileIn(allowed.FileName, `{"runbooks": ["health", "missing"]}`, ws); err == nil ||
		!strings.Contains(err.Error(), "runbooks/missing.rb.json does not exist") {
		t.Fatalf("a missing runbook saved: %v", err)
	}
	// Without a workspace, the file alone is checked, as before.
	if _, err = checkWorkspaceFile(allowed.FileName, `{"runbooks": ["missing"]}`); err != nil {
		t.Fatalf("the file alone: %v", err)
	}
}

// allowed.BeyondRole is the executor's runbookStepCapability for every step type
// that needs more than the hub control role holds (runbook_execute and
// jetstore_read, jets/hub/control's serviceCapabilities).
func TestHubAllowedBeyondRoleIsTheExecutorsCapabilities(t *testing.T) {
	role := map[string]bool{RunbookExecuteCapability: true, CapabilityReadData: true}
	types := []runbook.StepType{runbook.StepQuery, runbook.StepDDL, runbook.StepAssert, runbook.StepWait,
		runbook.StepRepeat, runbook.StepPause, runbook.StepManual, runbook.StepStartPending,
		runbook.StepStartPipeline, runbook.StepPutSchemaEvent, runbook.StepCompile}
	for _, st := range types {
		c := runbookStepCapability(st)
		want, beyond := "", c != "" && !role[c]
		if beyond {
			want = c
		}
		if got, ok := allowed.BeyondRole[st]; ok != beyond || got != want {
			t.Errorf("%s: BeyondRole %q (%v), the executor needs %q", st, got, ok, c)
		}
	}
	if len(allowed.BeyondRole) > len(types) {
		t.Errorf("BeyondRole names a step type this test does not list: %v", allowed.BeyondRole)
	}
}
