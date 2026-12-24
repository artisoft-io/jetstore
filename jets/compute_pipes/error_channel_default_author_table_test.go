package compute_pipes

import (
	"testing"
	"time"
)

// An author's own output_tables entry under the default error table's key, with a
// channel spec of its own. ensureDefaultErrorTable leaves the author's entry in
// place, so the table's channel_spec_name is not the sink's: the synthesised error
// channels fan into the sink named by the key (startDefaultErrorChannelFanIn), and
// the table's writer must drain that channel. Until December 2026 the writer
// drained the channel named by the table's channel_spec_name, which nothing writes,
// so the first row an operator reported blocked the fan-in, and the run hung.
func TestDefaultErrorRowsReachAnAuthoredTableWithItsOwnSpec(t *testing.T) {
	const authorSpec = "my_errors"
	cpConfig := &ComputePipesConfig{
		Channels: []ChannelSpec{{Name: authorSpec, Columns: []string{"err_msg"}}},
		OutputTables: []*TableSpec{{
			Key: DefaultErrorTableKey, Name: "public.my_errors", ChannelSpecName: authorSpec,
		}},
	}
	pipeConfig := []PipeSpec{{Apply: []TransformationSpec{{Type: "map_record"}, {Type: "map_record"}}}}
	if n := SynthesizeDefaultErrorChannels(cpConfig, pipeConfig); n != 2 {
		t.Fatalf("synthesised %d error channels, want 2", n)
	}
	cpConfig.PipesConfig = pipeConfig

	// The author's entry is kept, alone, with its own spec.
	var authored []*TableSpec
	for _, tbl := range cpConfig.OutputTables {
		if tbl.Key == DefaultErrorTableKey {
			authored = append(authored, tbl)
		}
	}
	if len(authored) != 1 || authored[0].ChannelSpecName != authorSpec || authored[0].Name != "public.my_errors" {
		t.Fatalf("the tables under %q are %+v, want the author's one entry", DefaultErrorTableKey, authored)
	}

	active, err := SelectActiveOutputTable(cpConfig.OutputTables, pipeConfig)
	if err != nil {
		t.Fatalf("SelectActiveOutputTable: %v", err)
	}
	if len(active) != 1 || active[0] != authored[0] {
		t.Fatalf("selected %+v, want the author's table", active)
	}
	cpConfig.OutputTables = active

	// The registry as StartComputePipes builds it: every channel spec is a channel
	// by its own name, and every error channel by its name.
	reg := &ChannelRegistry{ComputeChannels: map[string]*Channel{}, ClosedChannels: map[string]bool{}}
	for i := range cpConfig.Channels {
		spec := &cpConfig.Channels[i]
		reg.ComputeChannels[spec.Name] = &Channel{Name: spec.Name, Channel: make(chan []any), Config: spec}
	}
	names := defaultErrorChannelNames(pipeConfig)
	sinkSpec := cpConfig.GetChannelSpec(DefaultErrorChannelSpecName)
	for _, name := range names {
		reg.ComputeChannels[name] = &Channel{Name: name, Channel: make(chan []any), Config: sinkSpec}
	}

	done := make(chan struct{})
	defer close(done)
	if started := startDefaultErrorChannelFanIn(reg, cpConfig, done); started != len(names) {
		t.Fatalf("started %d copiers, want %d", started, len(names))
	}
	drains, err := reg.outputTableChannel(active[0])
	if err != nil {
		t.Fatalf("outputTableChannel: %v", err)
	}

	go func() {
		for _, name := range names {
			reg.ComputeChannels[name].Channel <- []any{name}
			reg.CloseChannel(name)
		}
	}()
	seen := 0
	timeout := time.After(2 * time.Second)
	for {
		select {
		case row, ok := <-drains.Channel:
			if !ok {
				if seen != len(names) {
					t.Errorf("the table's writer received %d rows, want %d", seen, len(names))
				}
				return
			}
			if len(row) != 1 {
				t.Errorf("the writer received %v", row)
			}
			seen++
		case <-timeout:
			t.Fatalf("after %d of %d rows the table's writer received nothing more: it drains %q, "+
				"which the error channels do not reach, and the run would hang", seen, len(names), drains.Name)
		}
	}
}
