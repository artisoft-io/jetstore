package datatable

import (
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/hub/contract"
)

// The hub contract's pipeline_run.failure_source holds the values the code
// writes, and no other, twice: its vocabulary, which a spoke's encoder holds
// the field to (an open enum), and its meaning, whose first sentence, "... one
// of: a, b, c.", lists them as jets_schema.json's description does
// (TestTheFailureSourceDescriptionNamesEveryValue). Both are the FailureSource
// constants of failure_details.go.
//
// It lives here rather than in jets/hub/contract because the values are read
// from this package's source (failureSourceValues), and because the contract
// imports no jetstore package: its tests should not pull in this one.
// jets/datatable does not import the contract, so there is no cycle.
func TestTheHubContractsFailureSourceNamesEveryValue(t *testing.T) {
	values := failureSourceValues(t)
	var field contract.Field
	found := false
	for _, f := range contract.FieldsOf(string(contract.KindPipelineRun)) {
		if f.Name == "failure_source" {
			field, found = f, true
		}
	}
	if !found {
		t.Fatal("the hub contract has no pipeline_run.failure_source field")
	}
	want := slices.Sorted(slices.Values(values))
	if field.Type != contract.FieldOpenEnum {
		t.Errorf("pipeline_run.failure_source is a %s, want an open enum", field.Type)
	}
	if got := slices.Sorted(slices.Values(field.Vocabulary)); !slices.Equal(got, want) {
		t.Errorf("pipeline_run.failure_source's vocabulary is %v, want the FailureSource values %v", got, want)
	}
	meaning := field.Meaning
	m := valueList.FindStringSubmatch(meaning)
	if m == nil {
		t.Fatalf("pipeline_run.failure_source's meaning does not open with its list of values: %q", meaning)
	}
	listed := strings.Split(m[1], ", ")
	slices.Sort(listed)
	if !slices.Equal(listed, want) {
		t.Errorf("pipeline_run.failure_source's meaning lists %v, want the FailureSource values %v", listed, want)
	}
}
