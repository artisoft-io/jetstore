package compute_pipes

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
)

// Tests that the operators which key records (hash, sort, group_by and merge)
// read a key the same way: the hash evaluator leaves the expression it is given
// as it is, a column whose name has parentheses is a column wherever a key names
// it, and a merge on columns compares them as sort_by orders them.

// One expression, two evaluators: the same evaluator both times, and the
// expression unchanged (a key that is not a column, and a domain key computed
// with partitions asked for).
func TestHashEvaluatorLeavesExpressionUnchanged(t *testing.T) {
	source := dkTestSource("none", map[string][]string{dkMixed: dkMixedKeyExpr})
	ctx := &BuilderContext{done: make(chan struct{})}
	for _, expr := range []*HashExpression{
		{Expr: "remove_mi(first)", ComputeDomainKey: true},
		{Expr: "remove_mi(first)", NbrJetsPartitionsAny: 4},
		{CompositeExpr: []string{"last", "format_date(dob)"}, ComputeDomainKey: true, NbrJetsPartitionsAny: 4},
		{DomainKey: dkMixed, ComputeDomainKey: true},
	} {
		before := *expr
		before.CompositeExpr = slices.Clone(expr.CompositeExpr)
		var got []any
		var built []string
		for i := range 2 {
			h, err := ctx.NewHashEvaluator(source, expr)
			if err != nil {
				t.Fatalf("%s: build %d: %v", before.String(), i, err)
			}
			v, err := h.ComputeHash(*dkTestRecords()[0])
			if err != nil {
				t.Fatalf("%s: build %d: %v", before.String(), i, err)
			}
			got = append(got, v)
			built = append(built, h.String())
		}
		if got[0] != got[1] || built[0] != built[1] {
			t.Errorf("%s: two builds differ: %v %v / %s %s", before.String(), got[0], got[1], built[0], built[1])
		}
		if !reflect.DeepEqual(*expr, before) {
			t.Errorf("expression changed by the build: %s, was %s", expr.String(), before.String())
		}
	}
}

// A column whose name has parentheses is that column in a hash (composite and
// alternate), in a domain key the hash computes, in a sort and a group_by (on
// the domain key and on the column), and in a merge key: every one accepts it
// and reads the same value.
func TestParenthesisedColumnIsAColumn(t *testing.T) {
	source := dkTestSource("none", map[string][]string{
		"Amount": {"amount (usd)"},
		"Pair":   {"last", "amount (usd)"},
	})
	ctx := &BuilderContext{done: make(chan struct{})}
	record := *dkTestRecords()[0] // amount (usd) is "10"

	pfs, err := ParsePreprocessingExpressions([]string{"last", "amount (usd)"}, true, source.Columns)
	if err != nil {
		t.Fatalf("ParsePreprocessingExpressions: %v", err)
	}
	if pf, ok := pfs[1].(*DefaultPF); !ok || pf.inputPos != 4 {
		t.Errorf("amount (usd) read as %s, want the column at 4", pfs[1].String())
	}

	// The hash: composite_expr and alternate_composite_expr.
	composite, err := ctx.NewHashEvaluator(source, &HashExpression{CompositeExpr: []string{"last", "amount (usd)"}, NoPartitions: true})
	if err != nil {
		t.Fatalf("hash composite_expr: %v", err)
	}
	columns, err := ctx.NewHashEvaluator(source, &HashExpression{CompositeExpr: []string{"last", "seq"}, NoPartitions: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.NewHashEvaluator(source, &HashExpression{Expr: "first",
		AlternateCompositeExpr: []string{"amount (usd)"}, NoPartitions: true}); err != nil {
		t.Errorf("hash alternate_composite_expr: %v", err)
	}
	r2 := slices.Clone(record)
	r2[3] = "10" // seq now holds what amount (usd) holds
	v1, _ := composite.ComputeHash(record)
	v2, _ := columns.ComputeHash(r2)
	if v1 != v2 {
		t.Errorf("hash on amount (usd) %v, want the hash of its value %v", v1, v2)
	}

	// The domain key, computed by the hash, and its value as sort and group_by read it.
	for name, want := range map[string]string{"Amount": "10", "Pair": "SMITH" + DomainKeyDelimit + "10"} {
		if got := hashDomainKey(t, source, name, record); got != want {
			t.Errorf("domain key %s: hash %q, want %q", name, got, want)
		}
		dkv, err := newDomainKeyValue(source, source.DomainKeySpec.DomainKeys[name].KeyExpr)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := dkv.value(&record); got != want {
			t.Errorf("domain key %s: value %q, want %q", name, got, want)
		}
	}

	// Sort and group_by, on the domain key and on the column.
	if _, out := runSort(t, source, &SortSpec{DomainKey: "Pair"}, dkTestRecords()); len(out) != 7 {
		t.Errorf("sort on domain key: %d records", len(out))
	}
	if _, out := runSort(t, source, &SortSpec{SortByColumn: []string{"amount (usd)"}}, dkTestRecords()); len(out) != 7 {
		t.Errorf("sort_by: %d records", len(out))
	}
	if _, out := runGroupBy(t, source, &GroupBySpec{DomainKey: "Pair"}, dkTestRecords()); len(out) != 7 {
		t.Errorf("group_by on domain key: %d bundles", len(out))
	}
	if _, out := runGroupBy(t, source, &GroupBySpec{GroupByName: []string{"amount (usd)"}}, dkTestRecords()); len(out) != 7 {
		t.Errorf("group_by_name: %d bundles", len(out))
	}

	// The merge, on the column alone and with another.
	for _, gb := range []GroupBySpec{
		{GroupByName: []string{"amount (usd)"}},
		{GroupByName: []string{"last", "amount (usd)"}},
		{DomainKey: "Pair"},
	} {
		main := [][]any{{"a", "x", "", "m1", "10"}, {"b", "y", "", "m2", "20"}}
		merged := [][][]any{{{"c", "x", "", "s1", "10"}, {"d", "y", "", "s2", "20"}}}
		if len(gb.DomainKey) > 0 {
			merged = [][][]any{{{"c", "X", "", "s1", "10"}, {"d", "Y", "", "s2", "20"}}}
		}
		got := runMergeOn(t, dkTestSource("none", map[string][]string{"Pair": {"last", "amount (usd)"}}),
			[]*InputChannel{dkTestSource("none", map[string][]string{"Pair": {"last", "amount (usd)"}})},
			&MergeSpec{MainGroupBy: gb}, main, merged, 3)
		if want := "[[m1 s1] [m2 s2]]"; fmt.Sprint(got) != want {
			t.Errorf("merge %+v: bundles %v, want %s", gb, got, want)
		}
	}
	// A main source keyed on the domain key and a merge source on its columns:
	// refused since 2026-11-29 (two columns compare upper-cased and joined, an
	// order no sort_by makes). One column against a one-part domain key under
	// hashing override none is accepted, the column read as a column.
	keyed := func() *InputChannel {
		return dkTestSource("none", map[string][]string{
			"Pair": {"last", "amount (usd)"}, "Amount": {"amount (usd)"}})
	}
	mctx := &BuilderContext{done: make(chan struct{})}
	if _, err := mctx.MakeMergeTransformationPipe(keyed(), []*InputChannel{keyed()},
		&OutputChannel{Channel: make(chan []any)},
		&TransformationSpec{Type: "merge", MergeConfig: &MergeSpec{MainGroupBy: GroupBySpec{DomainKey: "Pair"},
			MergeGroupBy: []*GroupBySpec{{GroupByName: []string{"last", "amount (usd)"}}}}}); err == nil {
		t.Errorf("merge on a domain key and on two columns: built, want refused")
	}
	got := runMergeOn(t, keyed(), []*InputChannel{keyed()},
		&MergeSpec{MainGroupBy: GroupBySpec{DomainKey: "Amount"},
			MergeGroupBy: []*GroupBySpec{{GroupByName: []string{"amount (usd)"}}}},
		[][]any{{"a", "x", "", "m1", "10"}}, [][][]any{{{"c", "X", "", "s1", "10"}}}, 3)
	if want := "[[m1 s1]]"; fmt.Sprint(got) != want {
		t.Errorf("merge on a domain key and on its one column: bundles %v, want %s", got, want)
	}
}

// sortThenMerge sorts both streams with sort_by on cols, as a pipeline does
// before a merge, and merges them on group_by_name cols.
func sortThenMerge(t *testing.T, cols []string, main, merged [][]any) [][]string {
	t.Helper()
	sorted := func(records [][]any) [][]any {
		in := make([]*[]any, 0, len(records))
		for _, r := range records {
			in = append(in, &r)
		}
		_, out := runSort(t, mergeKeyChannel("in", "none"), &SortSpec{SortByColumn: cols}, in)
		return out
	}
	return runMergeOn(t, mergeKeyChannel("main", "none"), []*InputChannel{mergeKeyChannel("merge", "none")},
		&MergeSpec{MainGroupBy: GroupBySpec{GroupByName: cols}}, sorted(main), [][][]any{sorted(merged)}, 2)
}

// A merge on several group_by_name columns, after a sort_by on the same columns,
// matches every key: the merge compares the columns part by part, case kept, as
// sort_by orders them. Until 2026-11-28 it compared their upper-cased joined
// text, so a key whose case put it in another order was missed, and two keys
// joining to the same text were one key.
func TestMergeOnColumnsAgreesWithSortBy(t *testing.T) {
	saved := DomainKeyDelimit
	defer func() { DomainKeyDelimit = saved }()
	for _, delimit := range []string{"", "|"} {
		DomainKeyDelimit = delimit
		cols := []string{"first", "last"}
		// Case: sort_by puts "Bob" before "ann"; upper-cased text puts ANN first.
		main := [][]any{{"ann", "lee", "m1"}, {"Bob", "ray", "m2"}}
		merged := [][]any{{"Bob", "ray", "s2"}, {"ann", "lee", "s1"}}
		if got, want := fmt.Sprint(sortThenMerge(t, cols, main, merged)), "[[m2 s2] [m1 s1]]"; got != want {
			t.Errorf("delimit %q, case: bundles %s, want %s", delimit, got, want)
		}
		// Case kept: ann and ANN are different keys, as sort_by and group_by have them.
		main = [][]any{{"ANN", "lee", "m1"}, {"ann", "lee", "m2"}}
		merged = [][]any{{"ann", "lee", "s2"}}
		if got, want := fmt.Sprint(sortThenMerge(t, cols, main, merged)), "[[m1] [m2 s2]]"; got != want {
			t.Errorf("delimit %q, case kept: bundles %s, want %s", delimit, got, want)
		}
		// Part boundaries: (a, bc) and (ab, c) are two keys, whatever the separator.
		main = [][]any{{"ab", "c", "m2"}, {"a", "bc", "m1"}}
		merged = [][]any{{"a", "bc", "s1"}, {"ab", "c", "s2"}}
		if got, want := fmt.Sprint(sortThenMerge(t, cols, main, merged)), "[[m1 s1] [m2 s2]]"; got != want {
			t.Errorf("delimit %q, boundary: bundles %s, want %s", delimit, got, want)
		}
	}
}

// A merge key part compares as sort_by orders it, a number as a number, and a
// nil part only equals nil, before any value. A number is not the string of its
// text: it comes before every string (until 2026-11-28 10 and "10" were equal).
func TestCmpMergeKeys(t *testing.T) {
	cases := []struct {
		lhs, rhs []any
		want     int
	}{
		{[]any{"a", "b"}, []any{"a", "b"}, 0},
		{[]any{"B"}, []any{"a"}, -1},
		{[]any{9}, []any{10}, -1},
		{[]any{int64(10)}, []any{"10"}, -1},
		{[]any{int32(9)}, []any{int64(10)}, -1},
		{[]any{int32(10)}, []any{10.0}, 0},
		{[]any{1}, []any{1.5}, -1},
		{[]any{[]byte("a")}, []any{"a"}, 0},
		{[]any{nil}, []any{nil}, 0},
		{[]any{nil}, []any{""}, -1},
		{[]any{"x", nil}, []any{"x", "a"}, -1},
		{[]any{[]byte("b")}, []any{[]byte("a")}, 1},
		{[]any{true}, []any{false}, 1},
	}
	for _, c := range cases {
		if got := cmpMergeKeys(c.lhs, c.rhs); got != c.want {
			t.Errorf("cmpMergeKeys(%v, %v) = %d, want %d", c.lhs, c.rhs, got, c.want)
		}
		if got := cmpMergeKeys(c.rhs, c.lhs); got != -c.want {
			t.Errorf("cmpMergeKeys(%v, %v) = %d, want %d", c.rhs, c.lhs, got, -c.want)
		}
	}
}
