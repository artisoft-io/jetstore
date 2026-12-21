package compute_pipes

import (
	"encoding/json"
	"strings"
	"testing"
)

// An operator passed over by its when is counted for the channels it would have
// written, and one that runs is counted as built; a channel reports WhenFalse
// only when it had operators and every one was passed over.
func TestAFalseWhenIsRecordedForItsOutputChannel(t *testing.T) {
	skipped := &TransformationSpec{
		Type:          "site_double",
		OutputChannel: OutputChannelConfig{Name: "rows.out", SpecName: "rows"},
		When:          &ExpressionNode{Type: "value", Expr: "0"},
	}
	ran := &TransformationSpec{
		Type:          "site_double",
		OutputChannel: OutputChannelConfig{Name: "rows.out", SpecName: "rows"},
		When:          &ExpressionNode{Type: "value", Expr: "1"},
	}
	for _, tc := range []struct {
		name  string
		specs []*TransformationSpec
		want  bool
	}{
		{"passed over", []*TransformationSpec{skipped}, true},
		{"run", []*TransformationSpec{ran}, false},
		{"one passed over and one run", []*TransformationSpec{skipped, ran}, false},
		{"no operator", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newSiteTestRig(t).withOperators(map[string]SiteOperatorFactory{
				"site_double": newDoublingOperator,
			})
			for _, spec := range tc.specs {
				if _, err := rig.ctx.BuildPipeTransformationEvaluator(rig.source, nil, nil, spec); err != nil {
					t.Fatalf("building: %v", err)
				}
			}
			if got := rig.registry.writtenOnlyByWhenFalse("rows.out"); got != tc.want {
				t.Errorf("writtenOnlyByWhenFalse = %v, want %v", got, tc.want)
			}
			if rig.registry.writtenOnlyByWhenFalse("rows.errors") {
				t.Error("a channel no operator was to write reports WhenFalse")
			}
		})
	}
}

// The edge says WhenFalse only when every sink folded into it does: a worker
// whose operator ran makes the edge's count a measurement.
func TestAnEdgeIsWhenFalseOnlyWhenEverySinkIs(t *testing.T) {
	r := func(whenFalse bool) ComputePipesResult {
		return ComputePipesResult{Type: SinkDbTable, InputChannel: "t", OutputChannel: "t", WhenFalse: whenFalse}
	}
	for _, tc := range []struct {
		name    string
		results []ComputePipesResult
		want    bool
	}{
		{"one passed over", []ComputePipesResult{r(true)}, true},
		{"two passed over", []ComputePipesResult{r(true), r(true)}, true},
		{"one of two passed over", []ComputePipesResult{r(true), r(false)}, false},
		{"one of two passed over, the other first", []ComputePipesResult{r(false), r(true)}, false},
		{"none", []ComputePipesResult{r(false)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := AggregateChannelResults(tc.results)
			if len(d) != 1 || d[0].WhenFalse != tc.want {
				t.Errorf("details %+v, want one edge with WhenFalse %v", d, tc.want)
			}
		})
	}
}

// The manifest entry carries when_false from the observed edge, still Written
// with 0 rows, and a manifest with nothing passed over has no when_false at all:
// it is what it was before the field existed.
func TestManifestSaysAWhenFalseLoadIsNotAnEmptyOne(t *testing.T) {
	cfg := &ComputePipesConfig{OutputTables: []*TableSpec{
		{Key: "skipped", Name: "jetsapi.skipped"},
		{Key: "empty", Name: "jetsapi.empty"},
	}}
	m := buildOrFail(t, cfg, []ObservedChannel{
		{OutputType: SinkDbTable, OutputChannel: "skipped", OutputLocation: "sql://jetsapi.skipped",
			LocationCount: 1, SinksCount: 1, WhenFalse: true},
		{OutputType: SinkDbTable, OutputChannel: "empty", OutputLocation: "sql://jetsapi.empty",
			LocationCount: 1, SinksCount: 1},
	})
	skipped, empty := m.Entries[0], m.Entries[1]
	if !skipped.WhenFalse || !skipped.Written || skipped.RecordsCount == nil || *skipped.RecordsCount != 0 {
		t.Errorf("skipped entry %+v, want when_false, written, 0 rows", skipped)
	}
	if empty.WhenFalse {
		t.Errorf("an empty load reads as passed over: %+v", empty)
	}
	buf, err := json.Marshal(m.Entries)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(buf), `"when_false"`); n != 1 {
		t.Errorf("when_false appears %d times in %s, want once, on the skipped entry", n, buf)
	}
}

// The writer the start builds for a table asks the registry about the table's
// own channel, so an operator passed over on it is what the writer reports.
func TestTheTableWriterReadsItsChannelsCount(t *testing.T) {
	spec := &ChannelSpec{Name: "rows", Columns: []string{"a"}}
	reg := &ChannelRegistry{ComputeChannels: map[string]*Channel{
		"loaded": {Name: "loaded", Channel: make(chan []any), Config: spec},
		"other":  {Name: "other", Channel: make(chan []any), Config: spec},
	}}
	tbl := &TableSpec{Key: "loaded", Name: "public.t", ChannelSpecName: "rows"}
	ch, err := reg.outputTableChannel(tbl)
	if err != nil {
		t.Fatal(err)
	}
	wt := reg.newOutputTableWriter(ch, nil, tbl, make(chan struct{}), make(chan error, 1))
	if wt.whenFalse == nil || wt.whenFalse() {
		t.Fatal("a writer whose channel no operator was to write reports WhenFalse")
	}
	reg.recordProducer([]string{"other"}, false)
	if wt.whenFalse() {
		t.Error("the writer reports another channel's operator")
	}
	reg.recordProducer([]string{"loaded"}, false)
	if !wt.whenFalse() {
		t.Error("the writer does not report its own channel's operator passed over")
	}
	if r := wt.result(); r.InputChannel != "loaded" || r.OutputChannel != "loaded" || r.OutputChannelSpec != "rows" {
		t.Errorf("edge %q -> %q of spec %q, want loaded -> loaded of spec rows", r.InputChannel, r.OutputChannel, r.OutputChannelSpec)
	}
}
