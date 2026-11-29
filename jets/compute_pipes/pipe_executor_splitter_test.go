package compute_pipes

import (
	"testing"
)

// An ext_count splitter cuts a key's rows into partitions of partition_row_count
// rows, and every partition reads the channel as the first one does: with the
// source's domain key spec and grouped-rows flag. A group_by on the domain key
// is how an operator shows it, since it refuses to build without the spec.
//
// Found 2026-11-29: the re-cut built its channel without either, so the second
// partition of a key failed to build its group_by while the first had built.
func TestExtCountSplitterCutsEveryPartitionWithTheDomainKey(t *testing.T) {
	rig := siteChannelRig(t)
	dk, err := ParseDomainKeyInfo("rows", "member_id")
	if err != nil {
		t.Fatal(err)
	}
	rig.source.DomainKeySpec = dk
	rows := make(chan []any, 3)
	for _, v := range []string{"1", "2", "3"} {
		rows <- []any{"a", v}
	}
	close(rows)
	rig.source.Channel = rows

	spec := &PipeSpec{
		Type:           "splitter",
		SplitterConfig: &SplitterSpec{Type: "ext_count", Column: "member_id", PartitionRowCount: 1},
		Apply: []TransformationSpec{{
			Type:          "group_by",
			OutputChannel: OutputChannelConfig{Name: "rows.out", SpecName: "rows"},
			GroupByConfig: &GroupBySpec{DomainKey: "rows"},
		}},
	}
	resultCh := make(chan ComputePipesResult, 8)
	rig.ctx.StartSplitterPipe(spec, rig.source, resultCh)

	select {
	case err := <-rig.ctx.errCh:
		t.Fatalf("a partition failed to build or run: %v", err)
	default:
	}
	// One bundle per partition: three partitions of one row each.
	got := 0
	for range rig.registry.ComputeChannels["rows.out"].Channel {
		got++
	}
	if got != 3 {
		t.Errorf("rows.out has %d bundles, want 3, one per partition", got)
	}
}
