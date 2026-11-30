package compute_pipes

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// A sort on a domain key orders by the domain key value as text whatever the
// key_expr, a key of plain columns included, so it agrees with the group_by and
// the merge that read the same value.

// A domain key of two plain columns, upper-cased: records of one domain key
// differing in case are together, and a group_by after the sort makes one bundle
// per domain key, for either hashing override.
func TestSortDomainKeyOfColumnsGroupsAsGroupBy(t *testing.T) {
	saved := DomainKeyDelimit
	defer func() { DomainKeyDelimit = saved }()
	records := func() []*[]any {
		return []*[]any{
			{"ann", "smith", "", "r1", ""},
			{"Bob", "Jones", "", "r2", ""},
			{"ANN", "SMITH", "", "r3", ""},
			{"bob", "jones", "", "r4", ""},
			{"Ann", "Smith", "", "r5", ""},
			{"ab", "z", "", "r6", ""},
			{"abc", "a", "", "r7", ""},
		}
	}
	for _, delimit := range []string{"", "|"} {
		DomainKeyDelimit = delimit
		for _, override := range []string{"none", "sha1"} {
			name := fmt.Sprintf("delimit %q override %s", delimit, override)
			source := dkTestSource(override, map[string][]string{"Name": {"first", "last"}})
			pipe, sorted := runSort(t, source, &SortSpec{DomainKey: "Name"}, records())
			if pipe.domainKey == nil {
				t.Fatalf("%s: expected the sort on the domain key value", name)
			}
			// The order is the text order of the domain key value, unhashed, the
			// order merge compares it in, records of one value in arrival order.
			var keys []string
			for _, r := range sorted {
				v, err := pipe.domainKey.value(&r)
				if err != nil {
					t.Fatal(err)
				}
				keys = append(keys, v)
			}
			if !slices.IsSorted(keys) {
				t.Errorf("%s: keys not in text order: %q", name, keys)
			}
			var smith []string
			for _, r := range sorted {
				if strings.EqualFold(r[1].(string), "smith") {
					smith = append(smith, r[3].(string))
				}
			}
			if !slices.Equal(smith, []string{"r1", "r3", "r5"}) {
				t.Errorf("%s: one domain key out of arrival order: %v", name, smith)
			}
			input := make([]*[]any, 0, len(sorted))
			for i := range sorted {
				input = append(input, &sorted[i])
			}
			_, bundles := runGroupBy(t, source, &GroupBySpec{DomainKey: "Name"}, input)
			got := bundleSeqs(bundles)
			// "abc","a" sorts before "ab","z" as text ("ABCA" < "ABZ", and
			// "ABC|A" < "AB|Z"), where column by column it sorts after.
			want := "[[r7] [r6] [r1 r3 r5] [r2 r4]]"
			if fmt.Sprint(got) != want {
				t.Errorf("%s: bundles %v, want %s", name, got, want)
			}
		}
	}
}

// A one-column key whose values are not strings sorts as their text, the order
// merge compares a key in, and a null sorts as an empty value, first.
func TestSortDomainKeyTextOrder(t *testing.T) {
	source := dkTestSource("none", map[string][]string{"N": {"amount (usd)"}})
	input := []*[]any{
		{"", "", "", "a", 9},
		{"", "", "", "b", 10},
		{"", "", "", "c", nil},
		{"", "", "", "d", 100},
		{"", "", "", "e", nil},
	}
	pipe, out := runSort(t, source, &SortSpec{DomainKey: "N"}, input)
	if pipe.domainKey == nil {
		t.Fatal("expected the sort on the domain key value")
	}
	if got, want := dkSeqs(out), []string{"c", "e", "b", "d", "a"}; !slices.Equal(got, want) {
		t.Errorf("sort order %v, want %v", got, want)
	}
	// sort_by still compares the column in its own type.
	_, byName := runSort(t, source, &SortSpec{SortByColumn: []string{"amount (usd)"}}, []*[]any{
		{"", "", "", "a", 9}, {"", "", "", "b", 10}, {"", "", "", "d", 100},
	})
	if got, want := dkSeqs(byName), []string{"a", "b", "d"}; !slices.Equal(got, want) {
		t.Errorf("sort_by order %v, want %v", got, want)
	}
}

// The sort does not change its config: a domain key is not copied into sort_by.
func TestSortDomainKeyLeavesConfigUnchanged(t *testing.T) {
	source := dkTestSource("none", map[string][]string{"Cols": {"last", "seq"}})
	config := &SortSpec{DomainKey: "Cols"}
	runSort(t, source, config, dkTestRecords())
	if config.SortByColumn != nil {
		t.Errorf("sort_by set to %v", config.SortByColumn)
	}
}
