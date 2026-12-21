package compute_pipes

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

// Columns of the aggregate tests (aggColumns): kind, lo, hi.
var (
	caseKindsCount    = `{"name": "hi", "type": "count", "expr": "*"}`
	caseKindsDistinct = `{"name": "hi", "type": "distinct_count", "expr": "hi"}`
	caseKindsSum      = `{"name": "hi", "type": "sum", "expr": "lo", "as_rdf_type": "double"}`
	caseKindsMin      = `{"name": "hi", "type": "min", "expr": "lo", "as_rdf_type": "double"}`
	caseKindsMax      = `{"name": "hi", "type": "max", "expr": "lo", "as_rdf_type": "double"}`
	caseKindsAvrg     = `{"name": "hi", "type": "avrg", "expr": "lo", "as_rdf_type": "double"}`
	caseKindsValue    = `{"name": "hi", "type": "value", "expr": "'v'"}`
	caseKindsEval     = `{"name": "hi", "type": "eval", "eval_expr": {"type": "select", "expr": "lo"}}`
)

// caseKindsRows take both branches of caseSpec, one after the other: the then
// first, then the else first, so that each branch reads what the other wrote.
var caseKindsRows = [][][]any{
	{{"a", 1.5, "x"}, {"b", 2.5, "y"}, {"a", 3.5, "z"}},
	{{"b", 1.5, "x"}, {"a", 2.5, "y"}, {"b", 3.5, "z"}},
}

// The pairs of column kinds two branches of a case may write one column with.
// A count or a distinct_count shares it only with its own kind; the others with
// each other. A refused pair stops the aggregate with a panic, but for a count
// and an avrg: the count's 0, written for the first row the case reads
// (rowRead), is a value avrg cannot average with, so the avrg ignores every
// value its branch takes and the column is the count.
var caseKindsPairs = []struct {
	then, elseExpr  string
	refused, panics bool
}{
	{caseKindsCount, caseKindsDistinct, true, true},
	{caseKindsDistinct, caseKindsCount, true, true},
	{caseKindsCount, caseKindsSum, true, true},
	{caseKindsCount, caseKindsMax, true, true},
	{caseKindsCount, caseKindsAvrg, true, false},
	{caseKindsCount, caseKindsValue, true, true},
	{caseKindsDistinct, caseKindsSum, true, true},
	{caseKindsDistinct, caseKindsMin, true, true},
	{caseKindsDistinct, caseKindsValue, true, true},
	{caseKindsCount, caseKindsCount, false, false},
	{caseKindsDistinct, caseKindsDistinct, false, false},
	{caseKindsSum, caseKindsMin, false, false},
	{caseKindsMin, caseKindsMax, false, false},
	{caseKindsAvrg, caseKindsSum, false, false},
	{caseKindsSum, caseKindsValue, false, false},
	{caseKindsValue, caseKindsEval, false, false},
}

func caseKindOf(col string) string {
	var c TransformationColumnSpec
	if err := json.Unmarshal([]byte(col), &c); err != nil {
		panic(err)
	}
	return c.Type
}

// Why the pairs are what they are: run each pair with the case's branches built
// by hand, as the builder built them until 2026-12-20, when it refused none.
func TestCaseColumnKindsThatStopTheAggregate(t *testing.T) {
	for _, p := range caseKindsPairs {
		name := caseKindOf(p.then) + " and " + caseKindOf(p.elseExpr)
		t.Run(name, func(t *testing.T) {
			then := buildAggEvals(t, "["+p.then+"]")
			elseExpr := buildAggEvals(t, "["+p.elseExpr+"]")
			when, err := (&BuilderContext{}).BuildExprNodeEvaluator("in", aggColumns, whenNode(t, whenKindIs("a")))
			if err != nil {
				t.Fatal(err)
			}
			eval := &caseExprEvaluator{
				caseExpr: []caseExprClause{{whenCase: when, thenCases: then}},
				elseExpr: elseExpr,
			}
			panicked := false
			for _, rows := range caseKindsRows {
				panicked = panicked || func() (panicked bool) {
					defer func() { panicked = recover() != nil }()
					current := make([]any, len(aggColumns))
					for r := range rows {
						if err := eval.Update(&current, &rows[r]); err != nil {
							t.Fatalf("row %d: %v", r, err)
						}
					}
					return false
				}()
			}
			if panicked != p.panics {
				t.Errorf("%s: the aggregate panicked: %v, want %v", name, panicked, p.panics)
			}
		})
	}
}

func whenNode(t *testing.T, s string) *ExpressionNode {
	t.Helper()
	var n ExpressionNode
	if err := json.Unmarshal([]byte(s), &n); err != nil {
		t.Fatal(err)
	}
	return &n
}

// The builder of a case column refuses the pairs that stop the aggregate,
// naming the column and the two kinds, and builds the others.
func TestCaseColumnBuilderRefusesACountSharingAColumn(t *testing.T) {
	for _, p := range caseKindsPairs {
		name := caseKindOf(p.then) + " and " + caseKindOf(p.elseExpr)
		var specs []TransformationColumnSpec
		if err := json.Unmarshal([]byte(caseSpec(p.then, p.elseExpr)), &specs); err != nil {
			t.Fatal(err)
		}
		columns := &aggColumns
		source := &InputChannel{Name: "in", Columns: columns, Config: &ChannelSpec{Name: "in"}}
		outCh := &OutputChannel{Name: "agg", Columns: columns, Config: &ChannelSpec{Name: "agg"}}
		_, err := (&BuilderContext{}).BuildTransformationColumnEvaluator(source, outCh, &specs[0])
		if (err != nil) != p.refused {
			t.Errorf("%s: built with error %v, want refused %v", name, err, p.refused)
			continue
		}
		if err != nil && (!strings.Contains(err.Error(), "column 'hi'") ||
			!strings.Contains(err.Error(), caseKindOf(p.then)) || !strings.Contains(err.Error(), caseKindOf(p.elseExpr))) {
			t.Errorf("%s: the error names neither the column nor the kinds: %v", name, err)
		}
	}
}

// caseKindsDoc is a document whose one aggregate carries the given columns.
func caseKindsDoc(columns string) string {
	return fmt.Sprintf(`{"cluster_config": {}, "pipes_config": [{"type": "fan_out",
	  "input_channel": {"type": "input", "name": "input_row"}, "apply": [{"type": "aggregate",
	  "new_record": true, "columns": %s, "output_channel": {"name": "agg.out"}}]}]}`, columns)
}

// The start refuses a case column whose branches share a column with a count
// and another kind (ValidatePipeSpecConfig), and so does the save, under its own
// finding code. Nested cases, cases in a map_reduce's phase and a lookup's
// values are read too; the pairs that run are not refused.
func TestStartAndSaveRefuseACountSharingACaseColumn(t *testing.T) {
	nested := `[{"type": "case", "case_expr": [{"when": ` + whenKindIs("a") + `, "then": [` + caseKindsCount + `]}],
	  "else_expr": [{"type": "case", "case_expr": [{"when": ` + whenKindIs("b") + `, "then": [` + caseKindsSum + `]}]}]}]`
	inMapReduce := `[{"name": "hi", "type": "map_reduce", "map_on": "kind", "apply_map": ` +
		caseSpec(caseKindsCount, caseKindsDistinct) + `, "apply_reduce": [{"name": "hi", "type": "sum", "expr": "hi"}]}]`
	mapReduceInCase := caseSpec(`{"name": "lo", "type": "map_reduce", "map_on": "kind", "apply_map": `+
		caseSpec(caseKindsCount, caseKindsDistinct)+`, "apply_reduce": [{"name": "lo", "type": "sum", "expr": "hi"}]}`, "")
	lookup := caseSpec(caseKindsCount, `{"type": "lookup", "lookup_name": "t", "key": [{"name": "k", "type": "select", "expr": "kind"}],
	  "values": [{"name": "hi", "type": "select", "expr": "v"}]}`)
	for _, c := range []struct {
		what, columns string
		refused       bool
	}{
		{"a count and a distinct_count", caseSpec(caseKindsCount, caseKindsDistinct), true},
		{"a count and a sum in nested cases", nested, true},
		{"a count and a distinct_count in a map_reduce phase", inMapReduce, true},
		{"a count and a distinct_count in a map_reduce in a case", mapReduceInCase, true},
		{"a count and a lookup value", lookup, true},
		{"two counts", caseSpec(caseKindsCount, caseKindsCount), false},
		{"a min and a max", caseSpec(caseKindsMin, caseKindsMax), false},
		{"a count and a sum outside a case", "[" + caseKindsCount + "," + caseKindsSum + "]", false},
	} {
		content := caseKindsDoc(c.columns)
		var cfg ComputePipesConfig
		if err := json.Unmarshal([]byte(content), &cfg); err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		startErr := (&CpipesStartup{}).ValidatePipeSpecConfig(&cfg, nil)
		if (startErr != nil) != c.refused {
			t.Errorf("%s: the start refuses it: %v, want %v", c.what, startErr, c.refused)
		}
		if startErr != nil && !strings.Contains(startErr.Error(), "the aggregate operator writing to channel 'agg.out'") {
			t.Errorf("%s: the start's error does not name the operator: %v", c.what, startErr)
		}
		errs := wsvalidate.ErrorsOnly(ValidateConfigDocument(content))
		if c.refused && (len(errs) != 1 || errs[0].Code != "cpipes_config_case_column_kind") {
			t.Errorf("%s: the save's errors are %+v, want one cpipes_config_case_column_kind", c.what, errs)
		}
		if !c.refused && len(errs) != 0 {
			t.Errorf("%s: the save's errors are %+v, want none", c.what, errs)
		}
	}
}
