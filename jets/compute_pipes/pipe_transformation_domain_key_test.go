package compute_pipes

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
)

// Tests for sort and group_by on a domain key whose key_expr wraps a column in
// a pre-processing function (format_date, remove_mi), and on a domain key whose
// key_expr names columns only.

var dkTestColumns = map[string]int{
	"first":        0,
	"last":         1,
	"dob":          2,
	"seq":          3,
	"amount (usd)": 4,
}

func dkTestSource(override string, keys map[string][]string) *InputChannel {
	columns := make(map[string]int, len(dkTestColumns))
	for k, v := range dkTestColumns {
		columns[k] = v
	}
	spec := &DomainKeysSpec{
		HashingOverride: override,
		DomainKeys:      make(map[string]*DomainKeyInfo),
	}
	for name, keyExpr := range keys {
		spec.DomainKeys[name] = &DomainKeyInfo{KeyExpr: keyExpr, ObjectType: name}
	}
	return &InputChannel{
		Name:          "in",
		Columns:       &columns,
		DomainKeySpec: spec,
	}
}

// dkTestRecords: the same person three ways (a middle initial, case, and the
// date written three ways), a second person, and an unreadable date.
func dkTestRecords() []*[]any {
	return []*[]any{
		{"martin f", "smith", "03/15/2001", "r1", "10"},
		{"anna", "jones", "1999-07-04", "r2", "20"},
		{"Martin", "Smith", "2001-03-15", "r3", "30"},
		{"MARTIN", "SMITH", "20010315", "r4", "40"},
		{"anna", "jones", "07/04/1999", "r5", "50"},
		{"bob", "brown", "not a date", "r6", "60"},
		{"martin", "smith", "2001-03-16", "r7", "70"},
	}
}

func dkSeqs(records [][]any) []string {
	out := make([]string, 0, len(records))
	for _, r := range records {
		out = append(out, r[3].(string))
	}
	return out
}

func runSort(t *testing.T, source *InputChannel, config *SortSpec, input []*[]any) (*SortTransformationPipe, [][]any) {
	t.Helper()
	outCh := make(chan []any)
	ctx := &BuilderContext{done: make(chan struct{})}
	pipe, err := ctx.NewSortTransformationPipe(source, &OutputChannel{Channel: outCh},
		&TransformationSpec{Type: "sort", SortConfig: config})
	if err != nil {
		t.Fatal(err)
	}
	var out [][]any
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for r := range outCh {
			out = append(out, r)
		}
	}()
	for _, r := range input {
		if err := pipe.Apply(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := pipe.Done(); err != nil {
		t.Fatal(err)
	}
	close(outCh)
	wg.Wait()
	return pipe, out
}

func runGroupBy(t *testing.T, source *InputChannel, config *GroupBySpec, input []*[]any) (*GroupByTransformationPipe, [][]any) {
	t.Helper()
	outCh := make(chan []any)
	ctx := &BuilderContext{done: make(chan struct{})}
	pipe, err := ctx.NewGroupByTransformationPipe(source, &OutputChannel{Channel: outCh},
		&TransformationSpec{Type: "group_by", GroupByConfig: config})
	if err != nil {
		t.Fatal(err)
	}
	var out [][]any
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for b := range outCh {
			out = append(out, b)
		}
	}()
	for _, r := range input {
		if err := pipe.Apply(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := pipe.Done(); err != nil {
		t.Fatal(err)
	}
	close(outCh)
	wg.Wait()
	return pipe, out
}

// bundleSeqs gives each bundle as its records' seq values.
func bundleSeqs(bundles [][]any) [][]string {
	out := make([][]string, 0, len(bundles))
	for _, b := range bundles {
		var seqs []string
		for _, r := range b {
			seqs = append(seqs, r.([]any)[3].(string))
		}
		out = append(out, seqs)
	}
	return out
}

// hashDomainKey computes the domain key as a hash column does
// (compute_domain_key), the value sort and group_by must agree with.
func hashDomainKey(t *testing.T, source *InputChannel, domainKey string, record []any) string {
	t.Helper()
	ctx := &BuilderContext{done: make(chan struct{})}
	h, err := ctx.NewHashEvaluator(source, &HashExpression{DomainKey: domainKey, ComputeDomainKey: true})
	if err != nil {
		t.Fatal(err)
	}
	v, err := h.ComputeHash(record)
	if err != nil {
		t.Fatal(err)
	}
	return v.(string)
}

const dkMixed = "Person"

var dkMixedKeyExpr = []string{"remove_mi(first)", "last", "format_date(dob)"}

// The domain key value is the value the hash operator computes the domain key
// from: equal to it with hashing override none, and its sha1 otherwise, for any
// separator and for a one-part key (which is not upper-cased under override none).
func TestDomainKeyValueMatchesHashOperator(t *testing.T) {
	saved := DomainKeyDelimit
	defer func() { DomainKeyDelimit = saved }()
	keyExprs := map[string][]string{
		dkMixed:   dkMixedKeyExpr,
		"OnePart": {"remove_mi(first)"},
		"Date":    {"format_date(dob)", "seq"},
	}
	for _, delimit := range []string{"", "|"} {
		DomainKeyDelimit = delimit
		for _, override := range []string{"none", "sha1"} {
			source := dkTestSource(override, keyExprs)
			for name, keyExpr := range keyExprs {
				dkv, err := newDomainKeyValue(source, keyExpr)
				if err != nil {
					t.Fatal(err)
				}
				for _, r := range dkTestRecords() {
					v, err := dkv.value(r)
					if err != nil {
						t.Fatal(err)
					}
					want := hashDomainKey(t, source, name, *r)
					got := v
					if override == "sha1" {
						got = uuid.NewSHA1(HashingSeed, []byte(v)).String()
					}
					if got != want {
						t.Errorf("delimit %q override %s key %s record %v: value %q gives %q, hash operator %q",
							delimit, override, name, *r, v, got, want)
					}
				}
			}
		}
	}
}

// sort on a mixed key_expr: by the domain key value, which puts the dates that
// are equal once normalised together, in the string order merge compares in.
func TestSortDomainKeyWithFunctions(t *testing.T) {
	source := dkTestSource("none", map[string][]string{dkMixed: dkMixedKeyExpr})
	pipe, out := runSort(t, source, &SortSpec{DomainKey: dkMixed}, dkTestRecords())
	if pipe.domainKey == nil {
		t.Fatal("expected the sort to be on the domain key value")
	}
	got := dkSeqs(out)
	// ANNA JONES 19990704 (r2, r5), BOB BROWN with an empty date (r6),
	// MARTIN SMITH 20010315 (r1, r3, r4 in arrival order), then 20010316 (r7).
	want := []string{"r2", "r5", "r6", "r1", "r3", "r4", "r7"}
	if !slices.Equal(got, want) {
		t.Errorf("sort order %v, want %v", got, want)
	}
	// The order is the string order of the domain key the hash operator computes.
	var previous string
	for i, r := range out {
		k := hashDomainKey(t, source, dkMixed, r)
		if i > 0 && strings.Compare(previous, k) > 0 {
			t.Errorf("record %d: domain key %q sorts before %q", i, k, previous)
		}
		previous = k
	}
}

// A format_date part sorts as its normalised date.
func TestSortDomainKeyFormatDateOrder(t *testing.T) {
	source := dkTestSource("none", map[string][]string{"D": {"format_date(dob)"}})
	input := []*[]any{
		{"", "", "03/15/2001", "a", ""},
		{"", "", "2000-12-31", "b", ""},
		{"", "", "2001-01-02", "c", ""},
		{"", "", "1999-06-30", "d", ""},
	}
	_, out := runSort(t, source, &SortSpec{DomainKey: "D"}, input)
	if got, want := dkSeqs(out), []string{"d", "b", "c", "a"}; !slices.Equal(got, want) {
		t.Errorf("sort order %v, want %v", got, want)
	}
}

// group_by on a mixed key_expr: records with the same domain key are one bundle.
func TestGroupByDomainKeyWithFunctions(t *testing.T) {
	for _, override := range []string{"none", "sha1"} {
		source := dkTestSource(override, map[string][]string{dkMixed: dkMixedKeyExpr})
		_, sorted := runSort(t, source, &SortSpec{DomainKey: dkMixed}, dkTestRecords())
		input := make([]*[]any, 0, len(sorted))
		for i := range sorted {
			input = append(input, &sorted[i])
		}
		pipe, out := runGroupBy(t, source, &GroupBySpec{DomainKey: dkMixed}, input)
		if pipe.domainKey == nil {
			t.Fatal("expected the group_by to be on the domain key value")
		}
		got := bundleSeqs(out)
		want := [][]string{{"r2", "r5"}, {"r6"}, {"r1", "r3", "r4"}, {"r7"}}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("override %s: bundles %v, want %v", override, got, want)
		}
		// Within a bundle one domain key, and a different one in the next bundle.
		previous := ""
		for i, b := range out {
			first := hashDomainKey(t, source, dkMixed, b[0].([]any))
			for _, r := range b {
				if k := hashDomainKey(t, source, dkMixed, r.([]any)); k != first {
					t.Errorf("override %s bundle %d holds domain keys %q and %q", override, i, first, k)
				}
			}
			if i > 0 && first == previous {
				t.Errorf("override %s bundles %d and %d share domain key %q", override, i-1, i, first)
			}
			previous = first
		}
	}
}

// A key_expr of columns only: sort orders by the domain key value too (since
// 2026-11-28, see pipe_transformation_sort_domain_key_test.go). A one-part key
// under hashing override none is the column as it is, so for string values the
// order is the column's, as naming the column gives it.
func TestDomainKeyOfColumnsUnchanged(t *testing.T) {
	source := dkTestSource("none", map[string][]string{"Last": {"last"}})
	byDK, outDK := runSort(t, source, &SortSpec{DomainKey: "Last"}, dkTestRecords())
	_, outName := runSort(t, source, &SortSpec{SortByColumn: []string{"last"}}, dkTestRecords())
	if byDK.domainKey == nil || byDK.sortBy != nil {
		t.Errorf("sort on a domain key of columns: positions %v, domain key value %v", byDK.sortBy, byDK.domainKey)
	}
	if !slices.Equal(dkSeqs(outDK), dkSeqs(outName)) {
		t.Errorf("sort order %v, by name %v", dkSeqs(outDK), dkSeqs(outName))
	}

	// group_by groups on the domain key value whatever the key_expr (since
	// 2026-11-28, see pipe_transformation_group_by_value_test.go). A one-part key
	// under hashing override none is the column as it is, case kept, so here it
	// groups as naming the column does ("smith"/"Smith" are different bundles).
	gkExpr := []string{"last"}
	gsource := dkTestSource("none", map[string][]string{"Last": gkExpr})
	input := dkTestRecords()
	gDK, bDK := runGroupBy(t, gsource, &GroupBySpec{DomainKey: "Last"}, input)
	_, bName := runGroupBy(t, gsource, &GroupBySpec{GroupByName: gkExpr}, dkTestRecords())
	if gDK.domainKey == nil {
		t.Errorf("group_by on a domain key of columns: expected the group on the domain key value")
	}
	if fmt.Sprint(bundleSeqs(bDK)) != fmt.Sprint(bundleSeqs(bName)) {
		t.Errorf("bundles %v, by name %v", bundleSeqs(bDK), bundleSeqs(bName))
	}
	if len(bDK) != len(input) {
		t.Errorf("expected one bundle per record (no two consecutive equal last names), got %v", bundleSeqs(bDK))
	}

	// A column whose name has parentheses is a column, not a function.
	psource := dkTestSource("none", map[string][]string{"Amount": {"amount (usd)"}})
	p, pout := runSort(t, psource, &SortSpec{DomainKey: "Amount"}, dkTestRecords())
	if p.domainKey == nil {
		t.Fatal("column with parentheses: expected the sort on the domain key value")
	}
	if got, err := p.domainKey.value(&pout[0]); err != nil || got != "10" {
		t.Errorf("column with parentheses: first value %q (%v), want 10", got, err)
	}
	g, _ := runGroupBy(t, psource, &GroupBySpec{DomainKey: "Amount"}, dkTestRecords())
	if g.domainKey == nil {
		t.Error("column with parentheses: expected the group_by on the domain key value")
	}
}

// A function on a column that is not an input column, or an unknown function,
// still refuses the build, naming the domain key and the column.
func TestDomainKeyWithFunctionRefusedAtBuild(t *testing.T) {
	cases := map[string][]string{
		"Missing": {"last", "format_date(birth_date)"},
		"Unknown": {"last", "soundex(first)"},
	}
	for name, keyExpr := range cases {
		source := dkTestSource("none", map[string][]string{name: keyExpr})
		ctx := &BuilderContext{done: make(chan struct{})}
		out := &OutputChannel{Channel: make(chan []any)}
		_, errSort := ctx.NewSortTransformationPipe(source, out,
			&TransformationSpec{Type: "sort", SortConfig: &SortSpec{DomainKey: name}})
		_, errGroup := ctx.NewGroupByTransformationPipe(source, out,
			&TransformationSpec{Type: "group_by", GroupByConfig: &GroupBySpec{DomainKey: name}})
		for op, err := range map[string]error{"sort": errSort, "group_by": errGroup} {
			if err == nil {
				t.Errorf("%s %s: expected the build to be refused", op, name)
				continue
			}
			msg := err.Error()
			if !strings.Contains(msg, "domain key '"+name+"'") || !strings.Contains(msg, keyExpr[1]) {
				t.Errorf("%s %s: unclear message: %s", op, name, msg)
			}
			if name == "Missing" && !strings.Contains(msg, "column birth_date not found") {
				t.Errorf("%s %s: message does not name the missing column: %s", op, name, msg)
			}
		}
	}
	// A plain column that is not an input column names the domain key and the
	// column; a domain key with no columns is refused, as the hash refuses it.
	source := dkTestSource("none", map[string][]string{"Plain": {"last", "nope"}, "Empty": {}})
	ctx := &BuilderContext{done: make(chan struct{})}
	_, err := ctx.NewSortTransformationPipe(source, &OutputChannel{Channel: make(chan []any)},
		&TransformationSpec{Type: "sort", SortConfig: &SortSpec{DomainKey: "Plain"}})
	if err == nil || !strings.Contains(err.Error(), "domain key 'Plain'") || !strings.Contains(err.Error(), "column nope not found") {
		t.Errorf("plain missing column: %v", err)
	}
	_, err = ctx.NewSortTransformationPipe(source, &OutputChannel{Channel: make(chan []any)},
		&TransformationSpec{Type: "sort", SortConfig: &SortSpec{DomainKey: "Empty"}})
	if err == nil || !strings.Contains(err.Error(), "has no columns") {
		t.Errorf("empty domain key: %v", err)
	}
}

// group_by_count still wins over a domain key, a key_expr with a function included.
func TestGroupByCountWinsOverDomainKeyWithFunction(t *testing.T) {
	source := dkTestSource("none", map[string][]string{dkMixed: dkMixedKeyExpr})
	pipe, out := runGroupBy(t, source, &GroupBySpec{DomainKey: dkMixed, GroupByCount: 3}, dkTestRecords())
	if pipe.domainKey != nil {
		t.Error("group_by_count should win over the domain key")
	}
	if got := bundleSeqs(out); fmt.Sprint(got) != "[[r1 r2 r3] [r4 r5 r6] [r7]]" {
		t.Errorf("bundles %v", got)
	}
}
