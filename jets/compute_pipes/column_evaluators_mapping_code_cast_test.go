package compute_pipes

import (
	"reflect"
	"testing"
)

// A code value mapping on a column whose rdf_type is not text was refused when
// the column was built, so a flag a sender codes as letters could not reach a
// bool property: mapped as is, the letter failed the cast. The mapping now
// applies before the cast for such a column, and the default, already of the
// rdf_type, is not mapped.

func castOf(t *testing.T, v, rdfType string) any {
	t.Helper()
	c, err := CastToRdfType(v, rdfType, nil)
	if err != nil {
		t.Fatalf("CastToRdfType(%q, %s): %v", v, rdfType, err)
	}
	return c
}

func TestMapCodeValueMappingBeforeTheCast(t *testing.T) {
	for _, c := range []struct {
		rdfType, input string
		cvm            map[string]string
		want           any
	}{
		{"bool", "Y", map[string]string{"Y": "true", "N": "false"}, castOf(t, "true", "bool")},
		{"bool", "N", map[string]string{"Y": "true", "N": "false"}, castOf(t, "false", "bool")},
		{"bool", "Q", map[string]string{"Y": "true", "__DEFAULT__": "false"}, castOf(t, "false", "bool")},
		{"int", "ONE", map[string]string{"ONE": "1"}, castOf(t, "1", "int")},
		{"double", "HALF", map[string]string{"HALF": "0.5"}, castOf(t, "0.5", "double")},
		// A value the mapping does not name is cast as it is
		{"int", "7", map[string]string{"ONE": "1"}, castOf(t, "7", "int")},
		// A code mapped to "" is empty: null
		{"bool", "U", map[string]string{"U": ""}, nil},
	} {
		ev, _ := buildInPlaceMapEval(t, "qty", "qty", &MapExpression{RdfType: c.rdfType, CodeValueMapping: c.cvm})
		record := []any{c.input, "x"}
		if err := ev.Update(&record, &record); err != nil {
			t.Errorf("%s %q: %v", c.rdfType, c.input, err)
		}
		if !reflect.DeepEqual(record[0], c.want) {
			t.Errorf("%s %q: got %#v, want %#v", c.rdfType, c.input, record[0], c.want)
		}
	}
}

// A code the mapping does not name and the cast refuses is rejected, as any value
// the cast refuses is; the default stands in for it, and is not mapped.
func TestMapCodeValueMappingBeforeTheCastRejectsAnUnmappedCode(t *testing.T) {
	cvm := map[string]string{"Y": "true", "false": "true"}
	ev, _ := buildInPlaceMapEval(t, "qty", "qty", &MapExpression{RdfType: "bool", CodeValueMapping: cvm})
	record := []any{"Q", "x"}
	if err := ev.Update(&record, &record); err == nil || record[0] != nil {
		t.Errorf("an unmapped code the cast refuses: got %#v, err %v; want null and the cast error", record[0], err)
	}
	ev, _ = buildInPlaceMapEval(t, "qty", "qty", &MapExpression{RdfType: "bool", CodeValueMapping: cvm, Default: "false"})
	record = []any{"Q", "x"}
	if err := ev.Update(&record, &record); err != nil {
		t.Errorf("with a default: %v", err)
	}
	// The default "false" is 0, and is not mapped to "true" by the entry "false".
	if record[0] != 0 {
		t.Errorf("with a default: got %#v, want the default 0", record[0])
	}
	record = []any{nil, "x"}
	_ = ev.Update(&record, &record)
	if record[0] != 0 {
		t.Errorf("an absent input: got %#v, want the default 0", record[0])
	}
}

// Each value of a cleansing function that returns several is mapped, on a text
// column (after the cast) as on any other (before it).
func TestMapCodeValueMappingOfSeveralValues(t *testing.T) {
	cvm := map[string]string{"A": "Active", "T": "Terminated", "N/A": "", "1": "10", "2": "20"}
	withDefault := map[string]string{"A": "Active", "__DEFAULT__": "Other"}
	single, array := new(false), new(true)
	for _, c := range []struct {
		name, rdfType, input string
		cvm                  map[string]string
		asArray              *bool
		want                 any
	}{
		{"text, an array property", "text", "A^T", cvm, array, []any{"Active", "Terminated"}},
		{"text, one value of an array property", "text", "A", cvm, array, []any{"Active"}},
		{"text, a single-valued property", "text", "A^T", cvm, single, "Active"},
		{"text, arity unknown", "text", "A^T", cvm, nil, []any{"Active", "Terminated"}},
		{"text, a code not mapped", "text", "A^X", cvm, array, []any{"Active", "X"}},
		{"text, __DEFAULT__ per value", "text", "A^X", withDefault, array, []any{"Active", "Other"}},
		{"text, a value mapped to blank", "text", "A^N/A^T", cvm, array, []any{"Active", "Terminated"}},
		{"text, one value left, arity unknown", "text", "A^N/A", cvm, nil, "Active"},
		{"text, every value mapped to blank", "text", "N/A^N/A", cvm, array, nil},
		{"text, no mapping", "text", "A^T", nil, array, []any{"A", "T"}},
		{"int, an array property", "int", "1^2", cvm, array, []any{10, 20}},
	} {
		ev, _ := buildInPlaceMapEval(t, "qty", "qty", &MapExpression{RdfType: c.rdfType,
			CleansingFunction: "split_on", Argument: "^", CodeValueMapping: c.cvm})
		ev.(*mapColumnEval).asArray = c.asArray
		record := []any{c.input, "x"}
		if err := ev.Update(&record, &record); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if !reflect.DeepEqual(record[0], c.want) {
			t.Errorf("%s: got %#v, want %#v", c.name, record[0], c.want)
		}
	}
}
