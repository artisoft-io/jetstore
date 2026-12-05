package compute_pipes

import (
	"reflect"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
)

// The column functions split_on, unique_split_on and slice_input return a
// []string, and CastToRdfType refused it as an unknown type, so a map column
// using one of them sent every record with a value to the error channel. A
// []string is now cast as a slice of its elements: several values for an array
// property, its first value for a single-valued one.

func TestCastStringSlice(t *testing.T) {
	for _, c := range []struct {
		name    string
		in      []string
		rdfType string
		isArray *bool
		want    any
	}{
		{"unknown arity, several values", []string{"a", "b"}, "text", nil, []any{"a", "b"}},
		{"unknown arity, one value", []string{"a"}, "text", nil, "a"},
		{"array property", []string{"a", "b"}, "text", new(true), []any{"a", "b"}},
		{"array property, one value", []string{"a"}, "text", new(true), []any{"a"}},
		{"single-valued property keeps the first", []string{"a", "b"}, "text", new(false), "a"},
		{"single-valued property skips a blank first", []string{" ", "b"}, "text", new(false), "b"},
		{"blank elements are skipped", []string{"a", "", "b"}, "text", new(true), []any{"a", "b"}},
		{"elements are cast to the rdf type", []string{"1", "2"}, "int", new(true), []any{1, 2}},
		{"empty slice is null", []string{}, "text", nil, nil},
		{"only blanks is null", []string{"", " "}, "text", new(false), nil},
	} {
		got, err := CastToRdfType(c.in, c.rdfType, c.isArray)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %#v, want %#v", c.name, got, c.want)
		}
	}
	// An element that does not cast is an error, as in a []any.
	if _, err := CastToRdfType([]string{"1", "x"}, "int", new(true)); err == nil {
		t.Error("an element that is not an int cast as an int")
	}
}

// withDataProperties sets the workspace's data properties for one test.
func withDataProperties(t *testing.T, props map[string]*rete.PropertyNode) {
	t.Helper()
	dataPropertyInfoMx.Lock()
	saved := dataPropertyInfoMap
	dataPropertyInfoMap = props
	dataPropertyInfoMx.Unlock()
	t.Cleanup(func() {
		dataPropertyInfoMx.Lock()
		dataPropertyInfoMap = saved
		dataPropertyInfoMx.Unlock()
	})
}

// mapSplit maps input column "codes" into output column out with the cleansing
// function and argument, and returns what it writes for value.
func mapSplit(t *testing.T, out, function, argument, value string) any {
	t.Helper()
	source := &InputChannel{Name: "in", Columns: &map[string]int{"codes": 0}, Config: &ChannelSpec{Name: "in"}}
	outCh := &OutputChannel{Name: "out", Columns: &map[string]int{out: 0}, Config: &ChannelSpec{Name: "out"}}
	expr := "codes"
	ev, err := (&BuilderContext{}).BuildMapTCEvaluator(source, outCh, &TransformationColumnSpec{
		Name: out, Type: "map", Expr: &expr,
		MapExpr: &MapExpression{CleansingFunction: function, Argument: argument, RdfType: "text"},
	})
	if err != nil {
		t.Fatalf("BuildMapTCEvaluator: %v", err)
	}
	markPerRecord(ev)
	input := []any{value}
	output := make([]any, 1)
	if err := ev.Update(&output, &input); err != nil {
		t.Fatalf("%s into %s: %v", function, out, err)
	}
	return output[0]
}

// A map column: a split into an array property keeps every value, into a
// single-valued property its first, and into a column that is not a data
// property every value when there are several.
func TestMapSplitIntoArrayAndSingleValuedProperties(t *testing.T) {
	withDataProperties(t, map[string]*rete.PropertyNode{
		"ex:codes": {Type: "text", AsArray: true},
		"ex:code":  {Type: "text"},
	})
	for _, c := range []struct {
		out, function, argument, value string
		want                           any
	}{
		{"ex:codes", "split_on", "^", "A1^B2^C3", []any{"A1", "B2", "C3"}},
		{"ex:codes", "split_on", "^", "A1", []any{"A1"}},
		{"ex:codes", "unique_split_on", "^", "A1^B2^A1", nil}, // checked by length below
		{"ex:code", "split_on", "^", "A1^B2", "A1"},
		{"ex:code", "slice_input", "^,1", "A1^B2^C3", "B2"},
		{"ex:code", "slice_input", "^,5", "A1^B2", nil},
		{"other", "split_on", "^", "A1^B2", []any{"A1", "B2"}},
		{"other", "split_on", "^", "A1", "A1"},
	} {
		got := mapSplit(t, c.out, c.function, c.argument, c.value)
		if c.function == "unique_split_on" {
			if s, ok := got.([]any); !ok || len(s) != 3 {
				t.Errorf("unique_split_on into %s: got %#v, want three values", c.out, got)
			}
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s(%s) of %q into %s: got %#v, want %#v", c.function, c.argument, c.value, c.out, got, c.want)
		}
	}
}

// The failure as it was met: a split into a text column is not an error.
func TestMapSplitIsNotAnUnknownType(t *testing.T) {
	withDataProperties(t, map[string]*rete.PropertyNode{})
	got := mapSplit(t, "codes_out", "split_on", ",", "a,b")
	if s, ok := got.([]any); !ok || len(s) != 2 {
		t.Errorf("got %#v", got)
	}
	if _, err := CastToRdfType([]string{"a"}, "text", nil); err != nil && strings.Contains(err.Error(), "unknown type") {
		t.Errorf("a []string is still an unknown type: %v", err)
	}
}
