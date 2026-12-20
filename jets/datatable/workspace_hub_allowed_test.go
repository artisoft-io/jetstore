package datatable

// The hub's allowed list saved against its workspace (allowed.InWorkspace,
// the seventeenth row's inWorkspace check), and a runbook it names saved
// against the list (allowed.RunbookInWorkspace, the runbook row's).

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
//
// Every step type is runbook.StepTypes(), the vocabulary's own list, so a step
// type added there is checked here without editing this test.
func TestHubAllowedBeyondRoleIsTheExecutorsCapabilities(t *testing.T) {
	role := map[string]bool{RunbookExecuteCapability: true, CapabilityReadData: true}
	types := runbook.StepTypes()
	known := map[runbook.StepType]bool{}
	for _, st := range types {
		known[st] = true
	}
	for st := range allowed.BeyondRole {
		if !known[st] {
			t.Errorf("BeyondRole names %q, which is not a step type (runbook.StepTypes)", st)
		}
	}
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
}

// The warning runs the other way: a runbook the workspace's allowed list names,
// saved with a step that would run unattended if the hub control role were
// widened, carries the warning the list's save gives, at the step. A runbook
// the list does not name, a workspace with no list or a list that does not
// decode, and a save with no workspace, give nothing.
func TestHubAllowedRunbookSaveWarnsWhenTheListNamesIt(t *testing.T) {
	const loader = `{"format": 1, "runbook": "loader", "steps": [
		{"id": "count", "type": "query", "returns": {"n": "integer"}},
		{"id": "loop", "type": "repeat", "max_count": 2, "until": {"output": "inner.n", "eq": 0},
			"steps": [{"id": "inner", "type": "query", "returns": {"n": "integer"}},
				{"id": "pending", "type": "start_pending"}]},
		{"id": "build", "type": "compile", "confirm": false},
		{"id": "asked", "type": "compile"}]}`
	list := func(content string) fstest.MapFS {
		return fstest.MapFS{allowed.FileName: {Data: []byte(content)}}
	}
	warnings, err := checkWorkspaceFileIn("runbooks/loader.rb.json", loader, list(`{"runbooks": ["loader"]}`))
	if err != nil || len(warnings) != 2 {
		t.Fatalf("a named runbook: %v %v", warnings, err)
	}
	// The same message as the list's save gives for the same runbook.
	fromList, err := checkWorkspaceFileIn(allowed.FileName, `{"runbooks": ["loader"]}`,
		fstest.MapFS{"runbooks/loader.rb.json": {Data: []byte(loader)}})
	if err != nil || len(fromList) != 2 {
		t.Fatalf("the list's save: %v %v", fromList, err)
	}
	for i, want := range []string{"/steps/1/steps/1", "/steps/2"} {
		w := warnings[i]
		if w.Severity != wsvalidate.Warning || w.Path != want || w.Message != fromList[i].Message ||
			fromList[i].Path != "/runbooks/0" {
			t.Errorf("warning %d: %+v, the list's %+v", i, w, fromList[i])
		}
	}
	if !strings.Contains(warnings[0].Message, "runbook loader, step pending (start_pending)") {
		t.Errorf("message %q", warnings[0].Message)
	}
	for name, ws := range map[string]fstest.MapFS{
		"a list that does not name it": list(`{"runbooks": ["other"]}`),
		"no list":                      {},
		"a list that does not decode":  list(`{"runbooks": "loader"}`),
	} {
		if warnings, err := checkWorkspaceFileIn("runbooks/loader.rb.json", loader, ws); err != nil || len(warnings) != 0 {
			t.Errorf("%s: %v %v", name, warnings, err)
		}
	}
	// Only runbooks/<name>.rb.json is the runbook the list names.
	named := list(`{"runbooks": ["loader"]}`)
	for _, name := range []string{"runbooks/sub/loader.rb.json", "other/loader.rb.json"} {
		if warnings, _ := checkWorkspaceFileIn(name, loader, named); len(warnings) != 0 {
			t.Errorf("%s: %v", name, warnings)
		}
	}
	if warnings, err := checkWorkspaceFile("runbooks/loader.rb.json", loader); err != nil || len(warnings) != 0 {
		t.Errorf("the file alone: %v %v", warnings, err)
	}
}
