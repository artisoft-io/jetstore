package datatable

import (
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/hub/contract"
)

// The hub contract's meaning of pipeline_run.failure_source lists the values
// the code writes, and no other, as jets_schema.json's description does
// (TestTheFailureSourceDescriptionNamesEveryValue): its first sentence, "...
// one of: a, b, c.", holds the FailureSource constants of failure_details.go.
//
// It lives here rather than in jets/hub/contract because the values are read
// from this package's source (failureSourceValues), and because the contract
// imports no jetstore package: its tests should not pull in this one.
// jets/datatable does not import the contract, so there is no cycle.
func TestTheHubContractsFailureSourceNamesEveryValue(t *testing.T) {
	values := failureSourceValues(t)
	var meaning string
	found := false
	for _, f := range contract.FieldsOf(string(contract.KindPipelineRun)) {
		if f.Name == "failure_source" {
			meaning, found = f.Meaning, true
		}
	}
	if !found {
		t.Fatal("the hub contract has no pipeline_run.failure_source field")
	}
	m := valueList.FindStringSubmatch(meaning)
	if m == nil {
		t.Fatalf("pipeline_run.failure_source's meaning does not open with its list of values: %q", meaning)
	}
	listed := strings.Split(m[1], ", ")
	slices.Sort(listed)
	want := slices.Sorted(slices.Values(values))
	if !slices.Equal(listed, want) {
		t.Errorf("pipeline_run.failure_source's meaning lists %v, want the FailureSource values %v", listed, want)
	}
}
