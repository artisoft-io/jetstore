package compute_pipes

import "testing"

// TestAggregateCountOfNoRowsIsZero: count gives 0 when it reads rows and counts
// none, as SQL's count does and as distinct_count does: over rows its where
// rejects, and over rows whose counted column is null. It gave null until
// 2026-12-20. A count of some rows is unchanged, and a count that read no row at
// all is still null, so a filter on it IS NOT NULL still drops the row an
// aggregate writes for a node that read nothing.
func TestAggregateCountOfNoRowsIsZero(t *testing.T) {
	nullHi := [][]any{{nil, "0", nil}, {nil, "0", nil}}
	loNotZero := [][]any{{nil, "1", "2"}, {nil, "30", "8"}}
	cases := []struct {
		name string
		spec string
		rows [][]any
		want any
	}{
		{"count of no input", `[{"name": "hi", "type": "count", "expr": "*"}]`, nil, nil},
		{"count with a where of no input", `[{"name": "hi", "type": "count", "expr": "*", "where": ` + whereLoIsZero + `}]`, nil, nil},
		{"count where no row matches", `[{"name": "hi", "type": "count", "expr": "*", "where": ` + whereLoIsZero + `}]`, loNotZero, int64(0)},
		{"count of a column always null", `[{"name": "hi", "type": "count", "expr": "hi"}]`, nullHi, int64(0)},
		{"distinct_count of no input", `[{"name": "hi", "type": "distinct_count", "expr": "hi"}]`, nil, int64(0)},
		{"count of two rows", `[{"name": "hi", "type": "count", "expr": "*"}]`, loNotZero, int64(2)},
		{"count where one row matches", `[{"name": "hi", "type": "count", "expr": "*", "where": ` + whereLoIsZero + `}]`,
			[][]any{{nil, "0", "2"}, {nil, "30", "8"}}, int64(1)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := runAgg(t, buildAggEvals(t, c.spec), c.rows)
			if got[2] != c.want {
				t.Errorf("%s = %v (%T), want %v (%T)", c.name, got[2], got[2], c.want, c.want)
			}
		})
	}
}

// TestMapReduceCountOfNoRowsIsZero: a count in a map_reduce's map is 0 for a
// key none of whose rows it counts, and the reduce adds it as 0.
func TestMapReduceCountOfNoRowsIsZero(t *testing.T) {
	spec := `[{"name": "hi", "type": "map_reduce", "map_on": "kind",
	  "apply_map": [{"name": "n", "type": "count", "expr": "*", "where": ` + whereLoIsZero + `}],
	  "apply_reduce": [{"name": "hi", "type": "sum", "expr": "n"}]}]`
	got := runAgg(t, buildAggEvals(t, spec), [][]any{{"a", "1", "2"}, {"b", "30", "8"}})
	if got[2] != int64(0) {
		t.Errorf("sum of the per-key counts = %v (%T), want 0", got[2], got[2])
	}
}
