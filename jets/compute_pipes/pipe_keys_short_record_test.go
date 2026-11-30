package compute_pipes

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Tests for a record shorter than a key column, read through the key
// pre-processing functions (a column, format_date, remove_mi): by a sort and a
// group_by on a domain key, by the hash operator, and by a merge on columns
// whose key has a function entry. A column past the end of the record reads as
// a null, as sort_by reads it, so the key is the key of the record with a null
// in that column. Until 2026-11-29 these paths panicked (index out of range).
// And, for the one mixed merge the merge accepts, the refusal of a source keyed
// on columns whose one entry is a function of its column.

// shortRecordSource is a source with columns seq, a and b, and domain keys AB
// (remove_mi(a), format_date(b)) and A (a), under hashing override override.
func shortRecordSource(override string) *InputChannel {
	columns := map[string]int{"seq": 0, "a": 1, "b": 2}
	return &InputChannel{
		Name:    "in",
		Columns: &columns,
		DomainKeySpec: &DomainKeysSpec{
			HashingOverride: override,
			DomainKeys: map[string]*DomainKeyInfo{
				"AB": {KeyExpr: []string{"remove_mi(a)", "format_date(b)"}, ObjectType: "AB"},
				"A":  {KeyExpr: []string{"a"}, ObjectType: "A"},
			},
		},
	}
}

// noPanic runs f and fails the test, naming what, if f panics.
func noPanic(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("%s panics: %v", what, r)
		}
	}()
	f()
}

// Each pre-processing function reads a column past the end of a record as a
// null: it writes what it writes for a null, and is not an error.
func TestPreprocessingFunctionShortRecordWritesANull(t *testing.T) {
	columns := &map[string]int{"seq": 0, "a": 1}
	for _, expr := range []string{"a", "format_date(a)", "remove_mi(a)"} {
		for _, toUpper := range []bool{true, false} {
			pfs, err := ParsePreprocessingExpressions([]string{expr}, toUpper, columns)
			if err != nil {
				t.Fatal(err)
			}
			for _, record := range [][]any{{}, {"r1"}} {
				var got, want bytes.Buffer
				var err error
				noPanic(t, fmt.Sprintf("%s on %v", expr, record), func() {
					err = pfs[0].ApplyPF(&got, &record)
				})
				if err != nil {
					t.Errorf("%s on %v: %v", expr, record, err)
				}
				if err := pfs[0].ApplyPF(&want, &[]any{"r1", nil}); err != nil {
					t.Fatal(err)
				}
				if got.String() != want.String() {
					t.Errorf("%s on %v: wrote %q, a null writes %q", expr, record, got.String(), want.String())
				}
			}
		}
	}
}

// shortRecords: r2 is shorter than both key columns and r4 than b; r3 holds
// nulls in them, so r2 and r3 have one key, and r4 the key of a null b.
func shortRecords() []*[]any {
	return []*[]any{
		{"r1", "x", "2001-01-01"},
		{"r2"},
		{"r3", nil, nil},
		{"r4", "x f"},
		{"r5", "x", nil},
	}
}

func seqsOf(records [][]any) []string {
	out := make([]string, 0, len(records))
	for _, r := range records {
		out = append(out, r[0].(string))
	}
	return out
}

// A sort on a domain key whose parts are functions sorts a short record as the
// record with nulls in its missing columns, and a group_by on that domain key
// puts them in one bundle.
func TestSortAndGroupByDomainKeyShortRecord(t *testing.T) {
	for _, override := range []string{"none", "sha1"} {
		source := shortRecordSource(override)
		var sorted [][]any
		noPanic(t, "sort on a domain key", func() {
			_, sorted = runSort(t, source, &SortSpec{DomainKey: "AB"}, shortRecords())
		})
		// "|" (r2, r3, in arrival order), "X|" (r4, r5), "X|20010101" (r1).
		if got, want := seqsOf(sorted), []string{"r2", "r3", "r4", "r5", "r1"}; !slices.Equal(got, want) {
			t.Errorf("%s: sort order %v, want %v", override, got, want)
		}
		input := make([]*[]any, 0, len(sorted))
		for i := range sorted {
			input = append(input, &sorted[i])
		}
		var bundles [][]any
		noPanic(t, "group_by on a domain key", func() {
			_, bundles = runGroupBy(t, source, &GroupBySpec{DomainKey: "AB"}, input)
		})
		var got [][]string
		for _, b := range bundles {
			var seqs []string
			for _, r := range b {
				seqs = append(seqs, r.([]any)[0].(string))
			}
			got = append(got, seqs)
		}
		if want := "[[r2 r3] [r4 r5] [r1]]"; fmt.Sprint(got) != want {
			t.Errorf("%s: bundles %v, want %s", override, got, want)
		}
	}
}

// The hash operator computes, for a short record, the hash or the domain key of
// the record with nulls in its missing columns: a composite_expr, a domain key
// of functions, and an alternate_composite_expr taken when the key is null.
func TestHashOperatorShortRecord(t *testing.T) {
	for _, tc := range []struct {
		name         string
		expr         *HashExpression
		short, nulls []any
	}{
		{"composite_expr", &HashExpression{CompositeExpr: []string{"remove_mi(a)", "format_date(b)"}, NoPartitions: true},
			[]any{"r2"}, []any{"r2", nil, nil}},
		{"composite_expr as a domain key", &HashExpression{CompositeExpr: []string{"a", "format_date(b)"}, ComputeDomainKey: true},
			[]any{"r2"}, []any{"r2", nil, nil}},
		{"domain_key", &HashExpression{DomainKey: "AB", ComputeDomainKey: true},
			[]any{"r2", "x f"}, []any{"r2", "x f", nil}},
		// The alternate key is taken when the key column is null.
		{"alternate_composite_expr", &HashExpression{Expr: "seq", AlternateCompositeExpr: []string{"a", "b"}, NoPartitions: true},
			[]any{nil}, []any{nil, nil, nil}},
	} {
		for _, override := range []string{"none", "sha1"} {
			ctx := &BuilderContext{done: make(chan struct{})}
			h, err := ctx.NewHashEvaluator(shortRecordSource(override), tc.expr)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			want, err := h.ComputeHash(tc.nulls)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			var got any
			noPanic(t, tc.name, func() { got, err = h.ComputeHash(tc.short) })
			if err != nil {
				t.Errorf("%s, %s: %v", tc.name, override, err)
			}
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("%s, %s: %v, the record with nulls gives %v", tc.name, override, got, want)
			}
		}
	}
}

// A merge on columns whose key has a function entry reads a column past the end
// of a record as a null, as it reads a plain column (and as sort_by does).
func TestMergeOnColumnsFunctionEntryShortRecord(t *testing.T) {
	for _, fnc := range []string{"remove_mi(last)", "format_date(last)"} {
		spec := &MergeSpec{MainGroupBy: GroupBySpec{GroupByName: []string{"first", fnc}}}
		var got [][]string
		noPanic(t, "the merge on "+fnc, func() {
			got = runMergeOnErr(t, mergeKeyChannel("main", "none"), []*InputChannel{mergeKeyChannel("merge", "none")},
				spec, [][]any{{"ann"}, {"bob", "2001-01-01", "m2"}},
				[][][]any{{{"ann"}, {"bob", "2001-01-01", "s2"}}}, 0)
		})
		if want := "[[ann ann] [bob bob]]"; fmt.Sprint(got) != want {
			t.Errorf("%s: bundles %v, want %s", fnc, got, want)
		}
	}
}

// In the one mixed merge the merge accepts (one column against a one-part
// domain key under hashing override none), a source keyed on columns whose one
// entry is a function of its column (remove_mi(k), format_date(k)) is refused
// at build, naming the source and the merge: its key is the function's output,
// while the domain key side is its column as it is. Until 2026-11-29 such a
// merge was built and missed matches. A column whose name has parentheses in it
// is a column, and is not refused.
func TestMixedMergeColumnsSideFunctionRefused(t *testing.T) {
	for _, entry := range []string{"remove_mi(k)", "format_date(k)"} {
		for _, mainOnColumns := range []bool{true, false} {
			spec := &MergeSpec{
				MainGroupBy:  GroupBySpec{DomainKey: "K"},
				MergeGroupBy: []*GroupBySpec{{GroupByName: []string{entry}}},
			}
			source := "merge"
			if mainOnColumns {
				spec = &MergeSpec{
					MainGroupBy:  GroupBySpec{GroupByName: []string{entry}},
					MergeGroupBy: []*GroupBySpec{{DomainKey: "K"}},
				}
				source = "main"
			}
			err := buildMerge(mixedMergeChannel("main", "none"), []*InputChannel{mixedMergeChannel("merge", "none")}, spec)
			name := fmt.Sprintf("%s, main on columns %v", entry, mainOnColumns)
			if err == nil {
				t.Errorf("%s: built, want refused", name)
				continue
			}
			for _, want := range []string{"source " + source + " ", entry, "function", "merge into merged",
				"declare a domain key"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s: error %q does not name %q", name, err, want)
				}
			}
		}
	}
	channel := func(name string) *InputChannel {
		c := mixedMergeChannel(name, "none")
		(*c.Columns)["f(k)"] = 3
		return c
	}
	if err := buildMerge(channel("main"), []*InputChannel{channel("merge")}, &MergeSpec{
		MainGroupBy:  GroupBySpec{DomainKey: "K"},
		MergeGroupBy: []*GroupBySpec{{GroupByName: []string{"f(k)"}}},
	}); err != nil {
		t.Errorf("a source keyed on a column named f(k): %v", err)
	}
}
