package compute_pipes

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Tests for what the merge refuses at build and what it reads without stopping
// the step: a merge_group_by list that is neither empty nor one entry per merge
// source, the one mix of a source keyed on columns and a source keyed on a
// domain_key that the merge accepts (its column read as the domain key side
// reads its one column), a domain key wrapping its column in a function in that
// mix, and a record shorter than a key column; and for the group_by on columns
// and the hash operator, the record or the channel that made them panic.

// A merge_group_by list that is not empty and does not have one entry per merge
// source is refused at build, naming the number of entries and of merge sources.
// Until 2026-11-29 such a list was ignored and every source keyed on
// main_group_by.
func TestMergeGroupByListOfTheWrongLengthRefused(t *testing.T) {
	main := mergeKeyChannel("main", "none")
	first := &GroupBySpec{GroupByName: []string{"first"}}
	for _, tc := range []struct {
		sources, entries int
	}{
		{2, 1}, {3, 2}, {1, 2}, {2, 3},
	} {
		var merged []*InputChannel
		for i := range tc.sources {
			merged = append(merged, mergeKeyChannel(fmt.Sprintf("m%d", i), "none"))
		}
		var list []*GroupBySpec
		for range tc.entries {
			list = append(list, first)
		}
		err := buildMerge(main, merged, &MergeSpec{MainGroupBy: *first, MergeGroupBy: list})
		if err == nil {
			t.Errorf("%d merge sources, %d merge_group_by entries: built, want refused", tc.sources, tc.entries)
			continue
		}
		for _, want := range []string{
			fmt.Sprintf("%d merge_group_by entries", tc.entries),
			fmt.Sprintf("%d merge sources", tc.sources),
			"merge into merged",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%d sources, %d entries: error %q does not say %q", tc.sources, tc.entries, err, want)
			}
		}
	}
	// An empty list, and a list with one entry per merge source, still build.
	merged := []*InputChannel{mergeKeyChannel("m0", "none"), mergeKeyChannel("m1", "none")}
	for _, list := range [][]*GroupBySpec{nil, {}, {first, first}} {
		if err := buildMerge(main, merged, &MergeSpec{MainGroupBy: *first, MergeGroupBy: list}); err != nil {
			t.Errorf("merge_group_by of %d entries for 2 merge sources: %v", len(list), err)
		}
	}
}

// In the one mix the merge accepts (one column against a one-part domain key
// under hashing override none), the column is read as the domain key side reads
// its one column: a string as it is, a null as empty, a date-time as its Unix
// seconds, any other value as its text. Until 2026-11-29 the column side was
// read through ComputeDomainKey, which stopped the step on any value that was
// not a string.
func TestMixedMergeColumnNotAStringMatches(t *testing.T) {
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"int", 42}, {"int64", int64(42)}, {"float64", 1.5}, {"date-time", ts}, {"null", nil},
		{"byte string", []byte("ab")}, {"bool", true},
	} {
		for _, mainOnDomainKey := range []bool{true, false} {
			spec := &MergeSpec{
				MainGroupBy:  GroupBySpec{DomainKey: "K"},
				MergeGroupBy: []*GroupBySpec{{GroupByName: []string{"k"}}},
			}
			if !mainOnDomainKey {
				spec = &MergeSpec{
					MainGroupBy:  GroupBySpec{GroupByName: []string{"k"}},
					MergeGroupBy: []*GroupBySpec{{DomainKey: "K"}},
				}
			}
			main := [][]any{{tc.value, "", "m1"}}
			merged := [][][]any{{{tc.value, "", "s1"}}}
			var got [][]string
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("%s, main on domain key %v: panics: %v", tc.name, mainOnDomainKey, r)
					}
				}()
				got = runMergeOnErr(t, mixedMergeChannel("main", "none"),
					[]*InputChannel{mixedMergeChannel("merge", "none")}, spec, main, merged, 2)
			}()
			if want := "[[m1 s1]]"; fmt.Sprint(got) != want {
				t.Errorf("%s, main on domain key %v: bundles %v, want %s", tc.name, mainOnDomainKey, got, want)
			}
		}
	}
}

// runMergeOnErr is runMergeOn reporting an Apply or Done error with t.Errorf
// rather than t.Fatal, so a table test goes on to its next case.
func runMergeOnErr(t *testing.T, mainSource *InputChannel, mergeSources []*InputChannel, spec *MergeSpec,
	mainRecords [][]any, mergeRecords [][][]any, seq int) [][]string {
	t.Helper()
	for i, ms := range mergeSources {
		ch := make(chan []any, len(mergeRecords[i]))
		for _, r := range mergeRecords[i] {
			ch <- r
		}
		close(ch)
		ms.Channel = ch
	}
	outCh := make(chan []any, len(mainRecords)+1)
	ctx := &BuilderContext{done: make(chan struct{})}
	pipe, err := ctx.MakeMergeTransformationPipe(mainSource, mergeSources, &OutputChannel{Channel: outCh},
		&TransformationSpec{Type: "merge", MergeConfig: spec})
	if err != nil {
		t.Errorf("build: %v", err)
		return nil
	}
	for _, r := range mainRecords {
		if err := pipe.Apply(&r); err != nil {
			t.Errorf("apply: %v", err)
			return nil
		}
	}
	if err := pipe.Done(); err != nil {
		t.Errorf("done: %v", err)
		return nil
	}
	close(outCh)
	var bundles [][]string
	for b := range outCh {
		var seqs []string
		for _, r := range b {
			seqs = append(seqs, r.([]any)[seq].(string))
		}
		bundles = append(bundles, seqs)
	}
	return bundles
}

// In that mix, a one-part domain key that wraps its column in a function
// (format_date, remove_mi) is refused at build, naming the source, the domain
// key and the merge: its value is the function's output, while the column is
// compared as it is. Until 2026-11-29 such a merge was built and missed matches.
func TestMixedMergeDomainKeyOfAFunctionRefused(t *testing.T) {
	for _, keyExpr := range []string{"format_date(k)", "remove_mi(k)"} {
		for _, mainOnDomainKey := range []bool{true, false} {
			channel := func(name string) *InputChannel {
				c := mixedMergeChannel(name, "none")
				c.DomainKeySpec.DomainKeys["F"] = &DomainKeyInfo{KeyExpr: []string{keyExpr}, ObjectType: "F"}
				return c
			}
			spec := &MergeSpec{
				MainGroupBy:  GroupBySpec{DomainKey: "F"},
				MergeGroupBy: []*GroupBySpec{{GroupByName: []string{"k"}}},
			}
			source := "main"
			if !mainOnDomainKey {
				spec = &MergeSpec{
					MainGroupBy:  GroupBySpec{GroupByName: []string{"k"}},
					MergeGroupBy: []*GroupBySpec{{DomainKey: "F"}},
				}
				source = "merge"
			}
			err := buildMerge(channel("main"), []*InputChannel{channel("merge")}, spec)
			name := fmt.Sprintf("%s, main on domain key %v", keyExpr, mainOnDomainKey)
			if err == nil {
				t.Errorf("%s: built, want refused", name)
				continue
			}
			for _, want := range []string{"source " + source + " ", "domain key 'F'", "function",
				"merge into merged", "declare a domain key"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s: error %q does not name %q", name, err, want)
				}
			}
		}
	}
	// A column whose name has parentheses in it is a column, not a function.
	channel := func(name string) *InputChannel {
		c := mixedMergeChannel(name, "none")
		(*c.Columns)["f(k)"] = 3
		c.DomainKeySpec.DomainKeys["F"] = &DomainKeyInfo{KeyExpr: []string{"f(k)"}, ObjectType: "F"}
		return c
	}
	if err := buildMerge(channel("main"), []*InputChannel{channel("merge")}, &MergeSpec{
		MainGroupBy:  GroupBySpec{DomainKey: "F"},
		MergeGroupBy: []*GroupBySpec{{GroupByName: []string{"k"}}},
	}); err != nil {
		t.Errorf("a domain key on a column named f(k): %v", err)
	}
}

// A merge on columns reads a key column past the end of a record as a null, as
// sort_by does, where it panicked.
func TestMergeOnColumnsShortRecord(t *testing.T) {
	spec := &MergeSpec{MainGroupBy: GroupBySpec{GroupByName: []string{"first", "last"}}}
	var got [][]string
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("the merge panics: %v", r)
			}
		}()
		got = runMergeOnErr(t, mergeKeyChannel("main", "none"), []*InputChannel{mergeKeyChannel("merge", "none")},
			spec, [][]any{{"ann"}, {"bob", "ray", "m2"}}, [][][]any{{{"ann"}, {"bob", "ray", "s2"}}}, 0)
	}()
	if want := "[[ann ann] [bob bob]]"; fmt.Sprint(got) != want {
		t.Errorf("bundles %v, want %s", got, want)
	}
}

// group_by on columns reads a group column past the end of a record as a null,
// as sort_by does: such records group with the records whose value is null.
// Until 2026-11-29 the step panicked (index out of range).
func TestGroupByShortRecordReadsNull(t *testing.T) {
	input := []*[]any{
		{"k1", "x", "r1"},
		{"k2", "x", "r2"},
		{"k1"},
		{},
		{nil, nil, "r5"},
	}
	var out [][]any
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("group_by panics: %v", r)
			}
		}()
		_, out = runGroupBy(t, gvTestSource("none", nil), &GroupBySpec{GroupByName: []string{"b"}}, input)
	}()
	var sizes []int
	for _, b := range out {
		sizes = append(sizes, len(b))
	}
	if got, want := fmt.Sprint(sizes), "[2 3]"; got != want {
		t.Errorf("bundle sizes %s, want %s", got, want)
	}
}

// The hash operator's error for a domain key on a channel with no domain keys
// spec names the channel, also when the channel has no channel spec (one built
// in code), where it panicked reading the spec's name.
func TestHashEvaluatorDomainKeyWithNoSpecNamesTheChannel(t *testing.T) {
	columns := map[string]int{"a": 0}
	source := &InputChannel{Name: "in", Columns: &columns}
	ctx := &BuilderContext{done: make(chan struct{})}
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("NewHashEvaluator panics: %v", r)
			}
		}()
		_, err = ctx.NewHashEvaluator(source, &HashExpression{DomainKey: "K", NoPartitions: true})
	}()
	if err == nil || !strings.Contains(err.Error(), "no domain key spec available on source 'in'") {
		t.Errorf("error %v, want one naming source 'in'", err)
	}
}
