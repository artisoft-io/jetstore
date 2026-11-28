package compute_pipes

import (
	"testing"
)

// The merge reads its sources' domain keys unhashed (hashing override none), and
// does so on its own copy of their domain keys spec: the spec is shared by every
// channel of the same channel spec, and an operator built after the merge on
// one of them keeps the spec's own hashing override.
func TestMergeLeavesSharedDomainKeysSpecUnchanged(t *testing.T) {
	columns := map[string]int{"k": 0, "v": 1}
	shared := &DomainKeysSpec{
		HashingOverride: "sha1",
		DomainKeys: map[string]*DomainKeyInfo{
			"K":  {KeyExpr: []string{"k"}, ObjectType: "K"},
			"KF": {KeyExpr: []string{"remove_mi(k)"}, ObjectType: "KF"},
		},
	}
	channel := func(name string) *InputChannel {
		return &InputChannel{Name: name, Channel: make(chan []any), Columns: &columns, DomainKeySpec: shared}
	}
	mainSource := channel("main")
	mergeSource := channel("merge")
	downstream := channel("main.merged")

	ctx := &BuilderContext{done: make(chan struct{})}
	merge, err := ctx.MakeMergeTransformationPipe(mainSource, []*InputChannel{mergeSource},
		&OutputChannel{Channel: make(chan []any)},
		&TransformationSpec{Type: "merge", MergeConfig: &MergeSpec{MainGroupBy: GroupBySpec{DomainKey: "K"}}})
	if err != nil {
		t.Fatal(err)
	}
	// The merge itself compares the domain keys unhashed.
	m := merge.(*MergeTransformationPipe)
	if m.mainHashEvaluator.hashingAlgo != HashingAlgo_None {
		t.Errorf("merge main key hashed with %s, want none", m.mainHashEvaluator.hashingAlgo)
	}
	if m.mergeHashEvaluators[0].hashingAlgo != HashingAlgo_None {
		t.Errorf("merge source key hashed with %s, want none", m.mergeHashEvaluators[0].hashingAlgo)
	}
	if v, err := m.mainHashEvaluator.ComputeHash([]any{"abc", "x"}); err != nil || v != "abc" {
		t.Errorf("merge main key %v (%v), want abc", v, err)
	}

	// The shared spec, and the channels that hold it, are as they were.
	if shared.HashingOverride != "sha1" {
		t.Errorf("shared spec hashing override is %q after the merge, want sha1", shared.HashingOverride)
	}
	for _, ch := range []*InputChannel{mainSource, mergeSource, downstream} {
		if ch.DomainKeySpec != shared {
			t.Errorf("channel %s no longer holds the shared spec", ch.Name)
		}
	}

	// A hash computing the domain key, built after the merge, hashes it.
	h, err := ctx.NewHashEvaluator(downstream, &HashExpression{DomainKey: "K", ComputeDomainKey: true})
	if err != nil {
		t.Fatal(err)
	}
	if h.hashingAlgo != HashingAlgo_SHA1 {
		t.Errorf("hash after the merge: algo %s, want sha1", h.hashingAlgo)
	}

	// A sort on a domain key with a function, built after the merge, upper-cases
	// a one-part key as a hashed domain key is.
	pipe, out := runSort(t, downstream, &SortSpec{DomainKey: "KF"}, []*[]any{{"b", "1"}, {"a f", "2"}})
	if pipe.domainKey == nil {
		t.Fatal("expected the sort on the domain key value")
	}
	if got, err := pipe.domainKey.value(&out[0]); err != nil || got != "A" {
		t.Errorf("sort domain key value %q (%v), want A (upper-cased)", got, err)
	}
}
