package compute_pipes

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// Tests that sort_by, group_by_name and the merge on columns use one relation
// for equal keys, that sort_by keeps the arrival order of records with equal
// keys, and that a null merge_group_by entry is refused at build.

// group_by_name calls two values equal exactly when sort_by and the merge do
// (cmpKeyValue): numbers of different Go types with the same value, and a []byte
// and the string of the same bytes, are one group.
func TestGroupByNameEqualAsSortBy(t *testing.T) {
	input := []*[]any{
		{int32(1), "x", "r1"},
		{int64(1), "x", "r2"},
		{1.0, "x", "r3"},
		{uint8(1), "x", "r4"},
		{int64(2), "x", "r5"},
		{[]byte("k"), "x", "r6"},
		{"k", "x", "r7"},
		{"K", "x", "r8"},
		{nil, "x", "r9"},
		{"", "x", "r10"},
	}
	_, out := runGroupBy(t, gvTestSource("none", nil), &GroupBySpec{GroupByName: []string{"a"}}, input)
	if got, want := gvBundles(out), "[[r1 r2 r3 r4] [r5] [r6 r7] [r8] [r9] [r10]]"; got != want {
		t.Errorf("bundles %s, want %s", got, want)
	}
}

// groupPartEqual is cmpKeyValue(...) == 0 on every pair of a set of values of
// every kind a record can hold.
func TestGroupPartEqualIsCmpKeyValue(t *testing.T) {
	values := []any{nil, "", "a", "A", []byte("a"), []byte(""), 0, int8(0), uint64(0), 0.0, float32(0.5), 0.5,
		int32(7), int64(7), uint(7), 7.0, "7", true, false, []string{"a"}, []string{"a"}}
	for _, l := range values {
		for _, r := range values {
			if got, want := groupPartEqual(l, r), cmpKeyValue(l, r) == 0; got != want {
				t.Errorf("groupPartEqual(%#v, %#v) = %v, cmpKeyValue says %v", l, r, got, want)
			}
		}
	}
}

// A group_by_name after a sort_by on the same column makes one bundle per key
// the sort put together, whatever the mix of Go types the column holds.
func TestGroupByAfterSortByOneBundlePerKey(t *testing.T) {
	rng := rand.New(rand.NewSource(20261129))
	gen := []func(n int) any{
		func(n int) any { return int32(n) },
		func(n int) any { return int64(n) },
		func(n int) any { return float64(n) },
		func(n int) any { return uint16(n) },
		func(n int) any { return fmt.Sprint(n) },
		func(n int) any { return []byte(fmt.Sprint(n)) },
		func(n int) any { return nil },
	}
	var in []*[]any
	for i := range 300 {
		v := gen[rng.Intn(len(gen))](rng.Intn(6))
		in = append(in, &[]any{v, "x", fmt.Sprint(i)})
	}
	_, sorted := runSort(t, gvTestSource("none", nil), &SortSpec{SortByColumn: []string{"a"}}, in)
	var grouped []*[]any
	for _, r := range sorted {
		grouped = append(grouped, &r)
	}
	_, bundles := runGroupBy(t, gvTestSource("none", nil), &GroupBySpec{GroupByName: []string{"a"}}, grouped)
	// The distinct keys, by cmpKeyValue, of the input.
	var keys []any
	for _, r := range in {
		if !slices.ContainsFunc(keys, func(k any) bool { return cmpKeyValue(k, (*r)[0]) == 0 }) {
			keys = append(keys, (*r)[0])
		}
	}
	if len(bundles) != len(keys) {
		t.Errorf("%d bundles for %d distinct keys", len(bundles), len(keys))
	}
	for i, b := range bundles {
		first := b[0].([]any)[0]
		for _, r := range b {
			if cmpKeyValue(first, r.([]any)[0]) != 0 {
				t.Errorf("bundle %d holds %#v and %#v", i, first, r.([]any)[0])
			}
		}
	}
}

// sort_by is stable: records with equal keys come out in the order they arrived
// in, on one column and on two, as the sort on a domain key keeps them.
func TestSortByIsStable(t *testing.T) {
	rng := rand.New(rand.NewSource(20261129))
	for _, cols := range [][]string{{"first"}, {"first", "last"}} {
		var in []*[]any
		for i := range 2000 {
			in = append(in, &[]any{"k" + fmt.Sprint(rng.Intn(3)), int64(rng.Intn(2)), i})
		}
		_, out := runSort(t, mergeKeyChannel("in", "none"), &SortSpec{SortByColumn: cols}, in)
		for i := 1; i < len(out); i++ {
			prev, cur := out[i-1], out[i]
			equal := cmpKeyValue(prev[0], cur[0]) == 0
			if len(cols) == 2 {
				equal = equal && cmpKeyValue(prev[1], cur[1]) == 0
			}
			if equal && prev[2].(int) > cur[2].(int) {
				t.Fatalf("sort_by %v: record %d (arrived %d) comes after record %d (arrived %d) with the same key",
					cols, i-1, prev[2], i, cur[2])
			}
		}
	}
}

// A null merge_group_by entry is refused at build, naming the entry, where it
// made the build panic.
func TestMergeNullMergeGroupByEntryRefused(t *testing.T) {
	main := mergeKeyChannel("main", "none")
	merged := []*InputChannel{mergeKeyChannel("m0", "none"), mergeKeyChannel("m1", "none")}
	spec := &MergeSpec{
		MainGroupBy:  GroupBySpec{GroupByName: []string{"first"}},
		MergeGroupBy: []*GroupBySpec{{GroupByName: []string{"first"}}, nil},
	}
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("the build panics: %v", r)
			}
		}()
		ctx := &BuilderContext{done: make(chan struct{})}
		_, err = ctx.MakeMergeTransformationPipe(main, merged, &OutputChannel{Channel: make(chan []any)},
			&TransformationSpec{Type: "merge", MergeConfig: spec})
	}()
	if err == nil || !strings.Contains(err.Error(), "merge_group_by entry 1 (merge source m1) is null") {
		t.Errorf("error %v, want one naming merge_group_by entry 1", err)
	}
	if _, err := MakeHashExpressionFromGroupByConfig(main, nil); err == nil {
		t.Errorf("MakeHashExpressionFromGroupByConfig(nil) gives no error")
	}
}
