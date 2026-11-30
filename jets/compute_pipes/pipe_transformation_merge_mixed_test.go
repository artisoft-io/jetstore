package compute_pipes

import (
	"fmt"
	"strings"
	"testing"
)

// Tests for the key the merge compares a source keyed on a domain_key on: the
// domain key value as a sort on that domain key makes it, upper-cased as the
// source's own domain keys spec says, unhashed; and for the one mix of a
// domain_key source and a source keyed on columns the merge accepts, the one
// where both sides compare the same text in the same order.

// mixedMergeChannel is a source with columns k, k2 and seq, and domain keys K
// (k) and K2 (k, k2) under hashing override override.
func mixedMergeChannel(name, override string) *InputChannel {
	columns := map[string]int{"k": 0, "k2": 1, "seq": 2}
	return &InputChannel{
		Name:    name,
		Columns: &columns,
		DomainKeySpec: &DomainKeysSpec{
			HashingOverride: override,
			DomainKeys: map[string]*DomainKeyInfo{
				"K":  {KeyExpr: []string{"k"}, ObjectType: "K"},
				"K2": {KeyExpr: []string{"k", "k2"}, ObjectType: "K2"},
			},
		},
	}
}

// sortedOnDomainKey returns records sorted as a sort on domainKey of source
// sorts them.
func sortedOnDomainKey(t *testing.T, source *InputChannel, domainKey string, records [][]any) [][]any {
	t.Helper()
	input := make([]*[]any, 0, len(records))
	for i := range records {
		r := records[i]
		input = append(input, &r)
	}
	_, out := runSort(t, source, &SortSpec{DomainKey: domainKey}, input)
	return out
}

// A one-part domain key whose own spec hashes is upper-cased by a sort on it, and
// the merge now compares it upper-cased too: b A a B sorts as A a b B, and the
// merge finds every match. Until 2026-11-29 the merge compared it case kept, so
// after A a b it passed over B in the merge source.
func TestMergeOnePartDomainKeyComparedAsSorted(t *testing.T) {
	saved := HashingAlgo
	defer func() { HashingAlgo = saved }()
	for _, tc := range []struct{ algo, override string }{
		{"", "sha1"}, {"", "md5"}, {"sha1", ""},
	} {
		HashingAlgo = tc.algo
		name := fmt.Sprintf("algo %q override %q", tc.algo, tc.override)
		mainSource := mixedMergeChannel("main", tc.override)
		mergeSource := mixedMergeChannel("merge", tc.override)
		main := sortedOnDomainKey(t, mainSource, "K",
			[][]any{{"b", "", "m-b"}, {"A", "", "m-A"}, {"a", "", "m-a"}, {"B", "", "m-B"}})
		merged := sortedOnDomainKey(t, mergeSource, "K",
			[][]any{{"b", "", "s-b"}, {"A", "", "s-A"}, {"a", "", "s-a"}, {"B", "", "s-B"}})
		got := runMergeOn(t, mainSource, []*InputChannel{mergeSource},
			&MergeSpec{MainGroupBy: GroupBySpec{DomainKey: "K"}}, main, [][][]any{merged}, 2)
		if want := "[[m-A s-A s-a m-a] [m-b s-b s-B m-B]]"; fmt.Sprint(got) != want {
			t.Errorf("%s: bundles %v, want %s", name, got, want)
		}
	}
}

// A one-part domain key under hashing override none is its column as it is, in
// the merge as in a sort on it: unchanged.
func TestMergeOnePartDomainKeyNoneCaseKept(t *testing.T) {
	mainSource := mixedMergeChannel("main", "none")
	mergeSource := mixedMergeChannel("merge", "none")
	main := sortedOnDomainKey(t, mainSource, "K",
		[][]any{{"b", "", "m-b"}, {"A", "", "m-A"}, {"a", "", "m-a"}})
	merged := sortedOnDomainKey(t, mergeSource, "K",
		[][]any{{"a", "", "s-a"}, {"B", "", "s-B"}, {"A", "", "s-A"}})
	got := runMergeOn(t, mainSource, []*InputChannel{mergeSource},
		&MergeSpec{MainGroupBy: GroupBySpec{DomainKey: "K"}}, main, [][][]any{merged}, 2)
	if want := "[[m-A s-A] [m-a s-a] [m-b]]"; fmt.Sprint(got) != want {
		t.Errorf("bundles %v, want %s", got, want)
	}
}

// buildMerge builds the merge and returns its build error.
func buildMerge(mainSource *InputChannel, mergeSources []*InputChannel, spec *MergeSpec) error {
	ctx := &BuilderContext{done: make(chan struct{})}
	_, err := ctx.MakeMergeTransformationPipe(mainSource, mergeSources,
		&OutputChannel{Name: "merged", Channel: make(chan []any)},
		&TransformationSpec{Type: "merge", MergeConfig: spec})
	return err
}

// A merge mixing a domain_key source with a source keyed on columns is refused
// at build, naming the source and the merge, when the two sides would not
// compare the same text in the same order: several columns on the columns side,
// or a domain key whose value is not its one column as it is (several parts, or
// upper-cased by its own spec).
func TestMixedMergeRefused(t *testing.T) {
	saved := HashingAlgo
	defer func() { HashingAlgo = saved }()
	HashingAlgo = ""
	for _, tc := range []struct {
		name     string
		override string
		spec     MergeSpec
		source   string
	}{
		{"several columns on a merge source", "none", MergeSpec{
			MainGroupBy:  GroupBySpec{DomainKey: "K"},
			MergeGroupBy: []*GroupBySpec{{GroupByName: []string{"k", "k2"}}},
		}, "merge"},
		{"several positions on a merge source", "none", MergeSpec{
			MainGroupBy:  GroupBySpec{DomainKey: "K"},
			MergeGroupBy: []*GroupBySpec{{GroupByPos: []int{0, 1}}},
		}, "merge"},
		{"several columns on the main source", "none", MergeSpec{
			MainGroupBy:  GroupBySpec{GroupByName: []string{"k", "k2"}},
			MergeGroupBy: []*GroupBySpec{{DomainKey: "K"}},
		}, "main"},
		{"one column against a domain key that hashes", "sha1", MergeSpec{
			MainGroupBy:  GroupBySpec{DomainKey: "K"},
			MergeGroupBy: []*GroupBySpec{{GroupByName: []string{"k"}}},
		}, "main"},
		{"one column against a domain key with no override", "", MergeSpec{
			MainGroupBy:  GroupBySpec{GroupByName: []string{"k"}},
			MergeGroupBy: []*GroupBySpec{{DomainKey: "K"}},
		}, "merge"},
		{"one column against a domain key of two parts", "none", MergeSpec{
			MainGroupBy:  GroupBySpec{DomainKey: "K2"},
			MergeGroupBy: []*GroupBySpec{{GroupByName: []string{"k"}}},
		}, "main"},
	} {
		err := buildMerge(mixedMergeChannel("main", tc.override),
			[]*InputChannel{mixedMergeChannel("merge", tc.override)}, &tc.spec)
		if err == nil {
			t.Errorf("%s: built, want refused", tc.name)
			continue
		}
		msg := err.Error()
		for _, want := range []string{"source " + tc.source + " ", "merge into merged", "declare a domain key"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s: error %q does not name %q", tc.name, msg, want)
			}
		}
	}
}

// The one mix the merge accepts, one column against a one-part domain key under
// hashing override none, compares like with like, case kept, and still matches,
// the domain key source sorted on its domain key and the other sorted by
// sort_by on its column.
func TestMixedMergeOneColumnAgainstNoneMatches(t *testing.T) {
	for _, mainOnDomainKey := range []bool{true, false} {
		mainSource := mixedMergeChannel("main", "none")
		mergeSource := mixedMergeChannel("merge", "none")
		records := func(prefix string) [][]any {
			return [][]any{{"b", "", prefix + "b"}, {"A", "", prefix + "A"}, {"a", "", prefix + "a"}, {"B", "", prefix + "B"}}
		}
		byDomainKey := func(source *InputChannel, prefix string) [][]any {
			return sortedOnDomainKey(t, source, "K", records(prefix))
		}
		bySortBy := func(source *InputChannel, prefix string) [][]any {
			in := records(prefix)
			input := make([]*[]any, 0, len(in))
			for i := range in {
				input = append(input, &in[i])
			}
			_, out := runSort(t, source, &SortSpec{SortByColumn: []string{"k"}}, input)
			return out
		}
		spec := &MergeSpec{
			MainGroupBy:  GroupBySpec{DomainKey: "K"},
			MergeGroupBy: []*GroupBySpec{{GroupByName: []string{"k"}}},
		}
		main, merged := byDomainKey(mainSource, "m-"), bySortBy(mergeSource, "s-")
		if !mainOnDomainKey {
			spec = &MergeSpec{
				MainGroupBy:  GroupBySpec{GroupByName: []string{"k"}},
				MergeGroupBy: []*GroupBySpec{{DomainKey: "K"}},
			}
			main, merged = bySortBy(mainSource, "m-"), byDomainKey(mergeSource, "s-")
		}
		got := runMergeOn(t, mainSource, []*InputChannel{mergeSource}, spec, main, [][][]any{merged}, 2)
		if want := "[[m-A s-A] [m-B s-B] [m-a s-a] [m-b s-b]]"; fmt.Sprint(got) != want {
			t.Errorf("main on domain key %v: bundles %v, want %s", mainOnDomainKey, got, want)
		}
	}
}
