package compute_pipes

import (
	"testing"
	"time"
)

// An output table whose key differs from its channel_spec_name: the step sends
// its rows on the channel named by the key (validateOutputChConfig names an sql
// output_channel after its output_table_key), so the table's writer must drain
// that channel. Until December 2026 it drained the channel named by the spec,
// which nothing writes, and the step's first send blocked for ever.
func TestOutputTableWriterDrainsTheChannelTheStepWrites(t *testing.T) {
	for _, tc := range []struct {
		name, key, spec string
	}{
		{"key equal to the spec name", "rows", "rows"},
		{"key differing from the spec name", "loaded_rows", "rows"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ComputePipesConfig{
				Channels: []ChannelSpec{{Name: tc.spec, Columns: []string{"a"}}},
				OutputTables: []*TableSpec{{
					Key: tc.key, Name: "public.t", ChannelSpecName: tc.spec,
					Columns: []TableColumnSpec{{Name: "a", RdfType: "text"}},
				}},
			}
			pipes := []PipeSpec{{
				Type:         "fan_out",
				InputChannel: InputChannelConfig{Name: "input_row"},
				Apply: []TransformationSpec{{
					Type:          "map_record",
					OutputChannel: OutputChannelConfig{Type: "sql", OutputTableKey: tc.key},
				}},
			}}
			startup := &CpipesStartup{CpConfig: *cfg}
			if err := startup.ValidatePipeSpecConfig(&startup.CpConfig, pipes); err != nil {
				t.Fatalf("the configuration is refused: %v", err)
			}
			oc := pipes[0].Apply[0].OutputChannel
			if oc.Name != tc.key || oc.SpecName != tc.spec {
				t.Fatalf("output channel %q of spec %q, want %q of spec %q", oc.Name, oc.SpecName, tc.key, tc.spec)
			}

			// The registry as StartComputePipes builds it: every channel spec is
			// a channel by its own name, and every output channel by its name.
			reg := &ChannelRegistry{ComputeChannels: map[string]*Channel{}, ClosedChannels: map[string]bool{}}
			for i := range startup.CpConfig.Channels {
				spec := &startup.CpConfig.Channels[i]
				reg.ComputeChannels[spec.Name] = &Channel{Name: spec.Name, Channel: make(chan []any), Config: spec}
			}
			reg.ComputeChannels[oc.Name] = &Channel{Name: oc.Name, Channel: make(chan []any),
				Config: &startup.CpConfig.Channels[0]}

			writes, err := reg.GetOutputChannel(oc.Name)
			if err != nil {
				t.Fatal(err)
			}
			drains, err := reg.outputTableChannel(startup.CpConfig.OutputTables[0])
			if err != nil {
				t.Fatal(err)
			}
			if drains.Name != tc.key {
				t.Errorf("the writer drains %q, want the table key %q", drains.Name, tc.key)
			}
			go func() { writes.Channel <- []any{"x"} }()
			select {
			case row := <-drains.Channel:
				if len(row) != 1 || row[0] != "x" {
					t.Errorf("the writer received %v, want the row the step sent", row)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("the step's row never reached the table writer: the step would block on its send and the run hang")
			}
		})
	}
}

func TestOutputTableWithNoChannelIsAnError(t *testing.T) {
	reg := &ChannelRegistry{ComputeChannels: map[string]*Channel{"rows": {Name: "rows"}}}
	if _, err := reg.outputTableChannel(&TableSpec{Key: "loaded_rows", ChannelSpecName: "rows"}); err == nil {
		t.Error("a table whose key names no channel was given one; it would be the spec's channel, which nothing writes")
	}
}
