package compute_pipes

import (
	"fmt"
	"strings"
	"testing"
)

// Tests for the value group_by compares: nil and []byte group values, the
// parts of a group_by_name / group_by_pos key, and a domain key of columns,
// which groups as the domain key's hash does.

var gvTestColumns = map[string]int{"a": 0, "b": 1, "seq": 2}

func gvTestSource(override string, keys map[string][]string) *InputChannel {
	columns := make(map[string]int, len(gvTestColumns))
	for k, v := range gvTestColumns {
		columns[k] = v
	}
	spec := &DomainKeysSpec{HashingOverride: override, DomainKeys: make(map[string]*DomainKeyInfo)}
	for name, keyExpr := range keys {
		spec.DomainKeys[name] = &DomainKeyInfo{KeyExpr: keyExpr, ObjectType: name}
	}
	return &InputChannel{Name: "in", Columns: &columns, DomainKeySpec: spec}
}

// gvBundles gives each bundle as its records' seq values (column 2).
func gvBundles(bundles [][]any) string {
	out := make([][]any, 0, len(bundles))
	for _, b := range bundles {
		var seqs []any
		for _, r := range b {
			seqs = append(seqs, r.([]any)[2])
		}
		out = append(out, seqs)
	}
	return fmt.Sprint(out)
}

// A nil group value is a value: the records that have it are a bundle of their
// own (consecutive nils together, as equal values are), and are not added to
// the bundle of the record that follows them.
func TestGroupByNilValueIsItsOwnGroup(t *testing.T) {
	input := []*[]any{
		{nil, "x", "r1"},
		{nil, "x", "r2"},
		{"k1", "x", "r3"},
		{"k1", "x", "r4"},
		{nil, "x", "r5"},
		{"k2", "x", "r6"},
		{nil, "x", "r7"},
	}
	_, out := runGroupBy(t, gvTestSource("none", nil), &GroupBySpec{GroupByName: []string{"a"}}, input)
	if got, want := gvBundles(out), "[[r1 r2] [r3 r4] [r5] [r6] [r7]]"; got != want {
		t.Errorf("bundles %s, want %s", got, want)
	}
}

// A []byte group value is compared by its bytes, and cannot panic.
func TestGroupByBytesValue(t *testing.T) {
	input := []*[]any{
		{[]byte("k1"), "x", "r1"},
		{[]byte("k1"), "x", "r2"},
		{[]byte("k2"), "x", "r3"},
		{nil, "x", "r4"},
		{[]byte("k2"), "x", "r5"},
	}
	_, out := runGroupBy(t, gvTestSource("none", nil), &GroupBySpec{GroupByPos: []int{0}}, input)
	if got, want := gvBundles(out), "[[r1 r2] [r3] [r4] [r5]]"; got != want {
		t.Errorf("bundles %s, want %s", got, want)
	}
}

// group_by_name compares the values part by part: two keys whose parts run
// together the same ("ab","c" and "a","bc") are different groups, a nil part
// differs from an empty one, and case is kept.
func TestGroupByNameComparesParts(t *testing.T) {
	input := []*[]any{
		{"ab", "c", "r1"},
		{"a", "bc", "r2"},
		{"a", "bc", "r3"},
		{"a", "", "r4"},
		{"a", nil, "r5"},
		{"a", nil, "r6"},
		{"A", nil, "r7"},
		{"a", []byte("x"), "r8"},
		{"a", []byte("x"), "r9"},
	}
	_, out := runGroupBy(t, gvTestSource("none", nil), &GroupBySpec{GroupByName: []string{"a", "b"}}, input)
	if got, want := gvBundles(out), "[[r1] [r2 r3] [r4] [r5 r6] [r7] [r8 r9]]"; got != want {
		t.Errorf("bundles %s, want %s", got, want)
	}
}

// A domain key of columns groups as the domain key's hash does: the records with
// the same domain key, as compute_domain_key computes it, are one bundle.
// Several parts are upper-cased and joined by the separator, so case does not
// split a group and parts that run together the same do not merge two groups
// when there is a separator; a one-part key under hashing override none is
// used as it is.
func TestGroupByDomainKeyOfColumnsGroupsAsTheHash(t *testing.T) {
	saved := DomainKeyDelimit
	defer func() { DomainKeyDelimit = saved }()
	input := func() []*[]any {
		return []*[]any{
			{"smith", "ann", "r1"},
			{"Smith", "Ann", "r2"},
			{"SMITH", "ANN", "r3"},
			{"smit", "hann", "r4"},
			{"jones", nil, "r5"},
			{"jones", "", "r6"},
			{"Jones", "x", "r7"},
		}
	}
	cases := []struct {
		delimit, override string
		keyExpr           []string
		want              string
	}{
		// No separator: smith+ann and smit+hann are the same domain key.
		{"", "none", []string{"a", "b"}, "[[r1 r2 r3 r4] [r5 r6] [r7]]"},
		{"", "sha1", []string{"a", "b"}, "[[r1 r2 r3 r4] [r5 r6] [r7]]"},
		// A separator keeps them apart.
		{"|", "none", []string{"a", "b"}, "[[r1 r2 r3] [r4] [r5 r6] [r7]]"},
		// One part under override none: as it is, case kept.
		{"|", "none", []string{"a"}, "[[r1] [r2] [r3] [r4] [r5 r6] [r7]]"},
		// One part hashed: upper-cased.
		{"|", "sha1", []string{"a"}, "[[r1 r2 r3] [r4] [r5 r6 r7]]"},
	}
	for _, c := range cases {
		DomainKeyDelimit = c.delimit
		source := gvTestSource(c.override, map[string][]string{"K": c.keyExpr})
		pipe, out := runGroupBy(t, source, &GroupBySpec{DomainKey: "K"}, input())
		if pipe.domainKey == nil {
			t.Errorf("delimit %q override %s key %v: expected the group on the domain key value", c.delimit, c.override, c.keyExpr)
		}
		if got := gvBundles(out); got != c.want {
			t.Errorf("delimit %q override %s key %v: bundles %s, want %s", c.delimit, c.override, c.keyExpr, got, c.want)
		}
		// Within a bundle one domain key, and a different one in the next bundle.
		previous := ""
		for i, b := range out {
			first := hashDomainKey(t, source, "K", b[0].([]any))
			for _, r := range b {
				if k := hashDomainKey(t, source, "K", r.([]any)); k != first {
					t.Errorf("delimit %q override %s key %v: bundle %d holds domain keys %q and %q",
						c.delimit, c.override, c.keyExpr, i, first, k)
				}
			}
			if i > 0 && first == previous {
				t.Errorf("delimit %q override %s key %v: bundles %d and %d share domain key %q",
					c.delimit, c.override, c.keyExpr, i-1, i, first)
			}
			previous = first
		}
	}
}

// A domain key of columns naming a column the input does not have still
// refuses the build, naming the domain key and the column.
func TestGroupByDomainKeyOfColumnsMissingColumn(t *testing.T) {
	source := gvTestSource("none", map[string][]string{"K": {"a", "nope"}})
	ctx := &BuilderContext{done: make(chan struct{})}
	_, err := ctx.NewGroupByTransformationPipe(source, &OutputChannel{Channel: make(chan []any)},
		&TransformationSpec{Type: "group_by", GroupByConfig: &GroupBySpec{DomainKey: "K"}})
	if err == nil {
		t.Fatal("expected the build to be refused")
	}
	for _, want := range []string{"domain key 'K'", "column nope not found"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q does not say %q", err.Error(), want)
		}
	}
}
