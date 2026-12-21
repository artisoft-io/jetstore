package compute_pipes

import "testing"

// Tests for an aggregate inside a case column (caseExprEvaluator): the case calls
// Done on the evaluators of every branch, so a distinct_count in a branch writes
// its count and not the values it holds, and it tells every branch that a row
// was read, so a count in a branch no row took is 0, not null.

// whenKindIs is the when clause of a branch taken by the rows of one kind.
func whenKindIs(kind string) string {
	return `{"lhs": {"type": "select", "expr": "kind"}, "op": "==", "rhs": {"type": "value", "expr": "'` + kind + `'"}}`
}

// caseSpec is a case column with one branch for the rows of kind "a", whose
// then and else write the given column specs.
func caseSpec(then, elseExpr string) string {
	s := `[{"type": "case", "case_expr": [{"when": ` + whenKindIs("a") + `, "then": [` + then + `]}]`
	if elseExpr != "" {
		s += `, "else_expr": [` + elseExpr + `]`
	}
	return s + `}]`
}

func TestCaseAggregateIsDone(t *testing.T) {
	rows := [][]any{
		{"a", "1", "x"}, {"a", "2", "x"}, {"a", "3", "y"},
		{"b", "4", "x"}, {"b", "5", "z"},
	}
	onlyB := [][]any{{"b", "4", "x"}, {"b", "5", "z"}}
	distinctHi := `{"name": "hi", "type": "distinct_count", "expr": "hi"}`
	countHi := `{"name": "hi", "type": "count", "expr": "*"}`
	countLo := `{"name": "lo", "type": "count", "expr": "*"}`
	cases := []struct {
		name string
		spec string
		rows [][]any
		col  int
		want any
	}{
		{"distinct_count in the branch taken", caseSpec(distinctHi, ""), rows, 2, int64(2)},
		{"distinct_count in else", caseSpec(`{"name": "lo", "type": "value", "expr": "'a'"}`, distinctHi), rows, 2, int64(2)},
		{"distinct_count in a branch no row took", caseSpec(distinctHi, ""), onlyB, 2, int64(0)},
		{"distinct_count in then and in else, one column", caseSpec(distinctHi, distinctHi), rows, 2, int64(3)},
		{"count in the branch taken", caseSpec(countHi, ""), rows, 2, int64(3)},
		{"count in else", caseSpec(`{"name": "lo", "type": "value", "expr": "'a'"}`, countHi), rows, 2, int64(2)},
		{"count in a branch no row took", caseSpec(countHi, ""), onlyB, 2, int64(0)},
		{"count in else no row took", caseSpec(countLo, countHi), [][]any{{"a", "1", "x"}}, 2, int64(0)},
		{"count in a case that read no row", caseSpec(countHi, countLo), nil, 2, nil},
		{"distinct_count in a case that read no row", caseSpec(distinctHi, ""), nil, 2, int64(0)},
		{"count in a nested case no row took",
			caseSpec(`{"type": "case", "case_expr": [{"when": `+whenKindIs("c")+`, "then": [`+countHi+`]}]}`, ""),
			rows, 2, int64(0)},
		{"count in a nested case whose outer branch no row took",
			caseSpec(`{"type": "case", "case_expr": [{"when": `+whenKindIs("b")+`, "then": [`+countHi+`]}]}`, ""),
			onlyB, 2, int64(0)},
		{"distinct_count in a nested case",
			caseSpec(`{"type": "case", "case_expr": [{"when": `+whenKindIs("a")+`, "then": [`+distinctHi+`]}]}`, ""),
			rows, 2, int64(2)},
		{"a value in a branch is unchanged", caseSpec(`{"name": "hi", "type": "value", "expr": "'v'"}`, ""), rows, 2, "v"},
		{"a min in a branch is unchanged", caseSpec(`{"name": "lo", "type": "min", "expr": "lo", "as_rdf_type": "int"}`, ""), rows, 1, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := runAgg(t, buildAggEvals(t, c.spec), c.rows)
			if got[c.col] != c.want {
				t.Errorf("%s = %v (%T), want %v (%T)", c.name, got[c.col], got[c.col], c.want, c.want)
			}
		})
	}
}

// TestCaseCountInMapReduce: a count in a case of a map_reduce's map is 0 for a
// key none of whose rows took its branch, and the reduce adds it as 0.
func TestCaseCountInMapReduce(t *testing.T) {
	spec := `[{"name": "hi", "type": "map_reduce", "map_on": "kind",
	  "apply_map": [{"name": "n", "type": "case", "case_expr": [{"when": ` + whenKindIs("c") + `,
	    "then": [{"name": "n", "type": "count", "expr": "*"}]}]}],
	  "apply_reduce": [{"name": "hi", "type": "sum", "expr": "n"}]}]`
	got := runAgg(t, buildAggEvals(t, spec), [][]any{{"a", "1", "2"}, {"b", "30", "8"}})
	if got[2] != int64(0) {
		t.Errorf("sum of the per-key counts = %v (%T), want 0", got[2], got[2])
	}
}
