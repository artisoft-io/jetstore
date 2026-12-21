package compute_pipes

import (
	"reflect"
	"strings"
	"testing"
)

func selectedKeys(tables []*TableSpec) []string {
	keys := make([]string, 0, len(tables))
	for _, tbl := range tables {
		keys = append(keys, tbl.Key)
	}
	return keys
}

// A jetrules step writes through jetrules_config.output_channels, which replace
// its output_channel. A sql entry there names a table no output_channel names, and
// that table must be selected, or the node registers and writes a channel that no
// writer drains.
func TestSelectActiveOutputTableKeepsJetrulesSqlChannels(t *testing.T) {
	tables := []*TableSpec{
		{Key: "unused", ChannelSpecName: "unused"},
		{Key: "rules_out", ChannelSpecName: "rules_out_spec"},
		{Key: "mapped", ChannelSpecName: "mapped"},
	}
	pipeConfig := []PipeSpec{{
		Apply: []TransformationSpec{
			{
				Type: "jetrules",
				JetrulesConfig: &JetrulesSpec{
					OutputChannels: []OutputChannelConfig{
						{Name: "Facts.out", Type: "stage", SpecName: "Facts"},
						{Name: "rules_out", Type: "sql", OutputTableKey: "rules_out"},
					},
				},
			},
			{
				Type:          "map_record",
				OutputChannel: OutputChannelConfig{Type: "sql", OutputTableKey: "mapped"},
			},
		},
	}}
	active, err := SelectActiveOutputTable(tables, pipeConfig)
	if err != nil {
		t.Fatalf("SelectActiveOutputTable: %v", err)
	}
	// The output_channel tables first, in the order they had before, then the rest.
	if got, want := selectedKeys(active), []string{"mapped", "rules_out"}; !reflect.DeepEqual(got, want) {
		t.Errorf("selected %v, want %v", got, want)
	}
}

// A table named by both an output_channel and a jetrules sql entry is selected once,
// at the output_channel's position.
func TestSelectActiveOutputTableJetrulesSqlChannelOnce(t *testing.T) {
	tables := []*TableSpec{
		{Key: "a", ChannelSpecName: "a"},
		{Key: "b", ChannelSpecName: "b"},
	}
	pipeConfig := []PipeSpec{{
		Apply: []TransformationSpec{
			{
				Type: "jetrules",
				JetrulesConfig: &JetrulesSpec{
					OutputChannels: []OutputChannelConfig{{Name: "b", Type: "sql", OutputTableKey: "b"}},
				},
			},
			{Type: "map_record", OutputChannel: OutputChannelConfig{Type: "sql", OutputTableKey: "a"}},
			{Type: "map_record", OutputChannel: OutputChannelConfig{Type: "sql", OutputTableKey: "b"}},
		},
	}}
	active, err := SelectActiveOutputTable(tables, pipeConfig)
	if err != nil {
		t.Fatalf("SelectActiveOutputTable: %v", err)
	}
	if got, want := selectedKeys(active), []string{"a", "b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("selected %v, want %v", got, want)
	}
}

// A key left on a further channel that is not of type sql names nothing the node
// registers, so it selects nothing; and a sql entry naming a table that does not
// exist is refused, naming the channel.
func TestSelectActiveOutputTableFurtherChannels(t *testing.T) {
	tables := []*TableSpec{{Key: "t", ChannelSpecName: "t"}}
	pipeConfig := []PipeSpec{{
		Apply: []TransformationSpec{{
			Type: "jetrules",
			JetrulesConfig: &JetrulesSpec{
				OutputChannels: []OutputChannelConfig{{Name: "Facts.out", Type: "stage", OutputTableKey: "t"}},
			},
		}},
	}}
	active, err := SelectActiveOutputTable(tables, pipeConfig)
	if err != nil {
		t.Fatalf("SelectActiveOutputTable: %v", err)
	}
	if len(active) != 0 {
		t.Errorf("selected %v, want none", selectedKeys(active))
	}

	pipeConfig[0].Apply[0].JetrulesConfig.OutputChannels[0] = OutputChannelConfig{
		Name: "missing", Type: "sql", OutputTableKey: "missing"}
	_, err = SelectActiveOutputTable(tables, pipeConfig)
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("got %v, want an error naming the missing table", err)
	}

	// The anonymize keys channel is one of the further channels too.
	pipeConfig = []PipeSpec{{
		Apply: []TransformationSpec{{
			Type: "anonymize",
			AnonymizeConfig: &AnonymizeSpec{
				KeysOutputChannel: &OutputChannelConfig{Type: "sql", OutputTableKey: "t"},
			},
		}},
	}}
	active, err = SelectActiveOutputTable(tables, pipeConfig)
	if err != nil {
		t.Fatalf("SelectActiveOutputTable: %v", err)
	}
	if got, want := selectedKeys(active), []string{"t"}; !reflect.DeepEqual(got, want) {
		t.Errorf("selected %v, want %v", got, want)
	}
}
