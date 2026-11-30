package compute_pipes

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Tests for the keys the merge operator compares: every source keyed the same
// way (hashing override none, whatever the main source's spec says), and
// group_by_pos resolved without changing the config and without depending on the
// order a map is iterated in.

// runMergeOn builds the merge on mainSource and mergeSources, feeds them, and
// returns each bundle as the values of column `seq` of its records.
func runMergeOn(t *testing.T, mainSource *InputChannel, mergeSources []*InputChannel, spec *MergeSpec,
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
	outCh := make(chan []any, 1)
	ctx := &BuilderContext{done: make(chan struct{})}
	pipe, err := ctx.MakeMergeTransformationPipe(mainSource, mergeSources, &OutputChannel{Channel: outCh},
		&TransformationSpec{Type: "merge", MergeConfig: spec})
	if err != nil {
		t.Fatal(err)
	}
	var bundles [][]string
	var wg sync.WaitGroup
	wg.Go(func() {
		for b := range outCh {
			var seqs []string
			for _, r := range b {
				seqs = append(seqs, r.([]any)[seq].(string))
			}
			bundles = append(bundles, seqs)
		}
	})
	for _, r := range mainRecords {
		if err := pipe.Apply(&r); err != nil {
			t.Fatal(err)
		}
	}
	if err := pipe.Done(); err != nil {
		t.Fatal(err)
	}
	close(outCh)
	wg.Wait()
	return bundles
}

func mergeKeyChannel(name, override string) *InputChannel {
	columns := map[string]int{"first": 0, "last": 1, "seq": 2}
	return &InputChannel{
		Name:    name,
		Columns: &columns,
		DomainKeySpec: &DomainKeysSpec{
			HashingOverride: override,
			DomainKeys: map[string]*DomainKeyInfo{
				"Person": {KeyExpr: []string{"first", "last"}, ObjectType: "Person"},
			},
		},
	}
}

// The main source is keyed as the merge sources are, unhashed, whatever its
// spec's hashing override, so a main spec that hashes still matches; and with no
// override and no JETS_DOMAIN_KEY_HASH_ALGO the build no longer fails.
func TestMergeMainKeyedAsMergeSources(t *testing.T) {
	saved := HashingAlgo
	defer func() { HashingAlgo = saved }()
	// Both streams in the merge's order: the columns part by part, case kept, as
	// sort_by orders them.
	main := [][]any{{"ann", "lee", "m1"}, {"bob", "ray", "m2"}}
	merged := [][][]any{{{"ann", "lee", "s1"}, {"bob", "ray", "s2"}}}
	want := [][]string{{"m1", "s1"}, {"m2", "s2"}}
	for _, tc := range []struct{ algo, override string }{
		{"", "sha1"}, {"", "md5"}, {"", ""}, {"sha1", ""}, {"", "none"},
	} {
		HashingAlgo = tc.algo
		for _, gb := range []GroupBySpec{
			{GroupByName: []string{"first", "last"}},
			{GroupByPos: []int{0, 1}},
		} {
			name := fmt.Sprintf("algo %q override %q %+v", tc.algo, tc.override, gb)
			mainSource := mergeKeyChannel("main", tc.override)
			mergeSource := mergeKeyChannel("merge", tc.override)
			got := runMergeOn(t, mainSource, []*InputChannel{mergeSource},
				&MergeSpec{MainGroupBy: gb}, main, merged, 2)
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("%s: bundles %v, want %v", name, got, want)
			}
			if mainSource.DomainKeySpec.HashingOverride != tc.override {
				t.Errorf("%s: main spec override changed to %q", name, mainSource.DomainKeySpec.HashingOverride)
			}
		}
	}
	// A main source with no domain keys spec, keyed on columns.
	HashingAlgo = ""
	mainSource := mergeKeyChannel("main", "")
	mainSource.DomainKeySpec = nil
	got := runMergeOn(t, mainSource, []*InputChannel{mergeKeyChannel("merge", "sha1")},
		&MergeSpec{MainGroupBy: GroupBySpec{GroupByName: []string{"first", "last"}}}, main, merged, 2)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("main with no domain keys spec: bundles %v, want %v", got, want)
	}
}

// One main key with a function, reused for the merge sources (no
// merge_group_by): the main source's key is built from the expression without
// changing it, so the merge sources' keys are built from it too.
func TestMergeMainKeyReusedForMergeSources(t *testing.T) {
	main := [][]any{{"ann f", "lee", "m1"}, {"bob", "ray", "m2"}}
	merged := [][][]any{{{"ann", "x", "s1"}, {"bob q", "y", "s2"}}}
	got := runMergeOn(t, mergeKeyChannel("main", "sha1"), []*InputChannel{mergeKeyChannel("merge", "sha1")},
		&MergeSpec{MainGroupBy: GroupBySpec{GroupByName: []string{"remove_mi(first)"}}}, main, merged, 2)
	if want := "[[m1 s1] [m2 s2]]"; fmt.Sprint(got) != want {
		t.Errorf("bundles %v, want %s", got, want)
	}
}

// group_by_pos is resolved without writing names into the config, so the same
// config builds the key again, identically.
func TestMakeHashExpressionLeavesConfigUnchanged(t *testing.T) {
	source := mergeKeyChannel("in", "none")
	config := &GroupBySpec{GroupByPos: []int{1, 0}}
	for i := range 2 {
		h, err := MakeHashExpressionFromGroupByConfig(source, config)
		if err != nil {
			t.Fatalf("build %d: %v", i, err)
		}
		if !slices.Equal(h.CompositeExpr, []string{"last", "first"}) {
			t.Errorf("build %d: composite %v, want [last first]", i, h.CompositeExpr)
		}
		if config.GroupByName != nil || !slices.Equal(config.GroupByPos, []int{1, 0}) {
			t.Errorf("build %d: config changed to %+v", i, *config)
		}
	}
	// group_by_name: the expression does not share the config's slice.
	config = &GroupBySpec{GroupByName: []string{"first", "last"}}
	h, err := MakeHashExpressionFromGroupByConfig(source, config)
	if err != nil {
		t.Fatal(err)
	}
	h.CompositeExpr[0] = "changed"
	if config.GroupByName[0] != "first" {
		t.Errorf("config group_by_name changed through the expression: %v", config.GroupByName)
	}
}

// A position is the column at that position in the channel's column list, and,
// for a channel with no list, the first name in sort order of those at that
// position: the same name on every build. A position whose listed name is
// listed again later has no name of its own and is refused.
func TestGroupByPosResolvedDeterministically(t *testing.T) {
	columns := map[string]int{"a": 0, "b": 1, "b_alias": 1, "c": 2, "aa": 1}
	listed := &InputChannel{Name: "listed", Columns: &columns,
		Config: &ChannelSpec{Name: "listed", Columns: []string{"a", "b", "c"}}}
	unlisted := &InputChannel{Name: "unlisted", Columns: &columns}
	for range 50 {
		for ch, want := range map[*InputChannel]string{listed: "b", unlisted: "aa"} {
			h, err := MakeHashExpressionFromGroupByConfig(ch, &GroupBySpec{GroupByPos: []int{1}})
			if err != nil {
				t.Fatal(err)
			}
			if h.Expr != want {
				t.Fatalf("%s: position 1 resolved to %q, want %q", ch.Name, h.Expr, want)
			}
		}
	}
	for _, pos := range []int{-1, 3} {
		if _, err := MakeHashExpressionFromGroupByConfig(listed, &GroupBySpec{GroupByPos: []int{pos}}); err == nil ||
			!strings.Contains(err.Error(), "out of range") {
			t.Errorf("position %d: %v, want out of range", pos, err)
		}
	}
	dupColumns := map[string]int{"a": 2, "b": 1}
	dup := &InputChannel{Name: "dup", Columns: &dupColumns,
		Config: &ChannelSpec{Name: "dup", Columns: []string{"a", "b", "a"}}}
	if _, err := MakeHashExpressionFromGroupByConfig(dup, &GroupBySpec{GroupByPos: []int{0}}); err == nil ||
		!strings.Contains(err.Error(), "listed more than once") {
		t.Errorf("duplicated column: %v, want refused", err)
	}
	if h, err := MakeHashExpressionFromGroupByConfig(dup, &GroupBySpec{GroupByPos: []int{2}}); err != nil || h.Expr != "a" {
		t.Errorf("duplicated column at its last position: %v %v", h, err)
	}
}
