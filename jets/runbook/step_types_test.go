package runbook

import (
	"slices"
	"testing"
)

// StepTypes, the vocabulary other packages read (the hub contract's step
// types among them), and the keys of stepFields, the types Decode knows the
// fields of, are one set. A type added to one and not the other would be
// decoded with any step's fields, or listed and never decoded as its own.
func TestStepTypesAreTheDecodersTypes(t *testing.T) {
	listed := StepTypes()
	seen := map[StepType]bool{}
	for _, typ := range listed {
		if seen[typ] {
			t.Errorf("StepTypes lists %q twice", typ)
		}
		seen[typ] = true
		if _, ok := stepFields[typ]; !ok {
			t.Errorf("StepTypes lists %q, which stepFields does not", typ)
		}
	}
	for typ := range stepFields {
		if !slices.Contains(listed, typ) {
			t.Errorf("stepFields has %q, which StepTypes does not list", typ)
		}
	}
}
