package compute_pipes

import (
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/compute_pipes/pipesmodel"
)

// The binding of an output channel of type sql to its output_table_key, which
// validateOutputChConfig makes at the start: for a jetrules step's
// jetrules_config.output_channels, whose entries of type sql need no name
// (validateJetrulesOutputChannelName), and for a site operator's
// site_config.output_channels, whose entries of type sql are bound as the
// built-in operators' are (validateSiteOperator).

// bindingTestConfig has one channel spec and two output tables of that spec,
// keyed other than the spec, so that a channel bound to its key is told apart
// from one left with the spec's name.
func bindingTestConfig() ComputePipesConfig {
	return ComputePipesConfig{
		Channels: []ChannelSpec{{Name: "rows", Columns: siteTestColumns}},
		OutputTables: []*TableSpec{
			{Key: "rows_t", Name: "public.rows_t", ChannelSpecName: "rows",
				Columns: []TableColumnSpec{{Name: "member_id", RdfType: "text"}, {Name: "value", RdfType: "int"}}},
			{Key: "rows_t2", Name: "public.rows_t2", ChannelSpecName: "rows",
				Columns: []TableColumnSpec{{Name: "member_id", RdfType: "text"}, {Name: "value", RdfType: "int"}}},
		},
	}
}

func validateOneStep(t *testing.T, spec TransformationSpec) ([]PipeSpec, error) {
	t.Helper()
	pipes := []PipeSpec{{
		Type:         "fan_out",
		InputChannel: InputChannelConfig{Name: "input_row"},
		Apply:        []TransformationSpec{spec},
	}}
	startup := &CpipesStartup{CpConfig: bindingTestConfig()}
	return pipes, startup.ValidatePipeSpecConfig(&startup.CpConfig, pipes)
}

// An entry of type sql in jetrules_config.output_channels needs no name: it is
// named after its output_table_key. Until December 2026 it was refused without
// one, and the name it had to carry was then overwritten. An entry of any other
// type is still refused without a name.
func TestJetrulesSqlOutputChannelNeedsNoName(t *testing.T) {
	for _, tc := range []struct {
		what    string
		channel OutputChannelConfig
		// wantErr is a part of the error, "" when the step is accepted.
		wantErr string
		// wantName is the channel's name once accepted.
		wantName string
	}{
		{"an unnamed sql entry with a key", OutputChannelConfig{Type: "sql", OutputTableKey: "rows_t"}, "", "rows_t"},
		{"a sql entry named other than its key", OutputChannelConfig{Type: "sql", Name: "x", OutputTableKey: "rows_t"}, "", "rows_t"},
		{"an unnamed sql entry with no key", OutputChannelConfig{Type: "sql"},
			"must provide output_table_key when output_channel type is 'sql'", ""},
		{"an unnamed sql entry whose key names no table", OutputChannelConfig{Type: "sql", OutputTableKey: "nope"},
			"output_table_key 'nope' which does not exist", ""},
		{"an unnamed stage entry", OutputChannelConfig{Type: "stage", SpecName: "rows", WriteStepId: "s1"},
			"jetrules operator output channel 0 has no name", ""},
		{"an entry with no type, no name and no key", OutputChannelConfig{SpecName: "rows"},
			"jetrules operator output channel 0 has no name (only an output channel of type 'sql' may omit it", ""},
		{"an unnamed entry with a key and no type", OutputChannelConfig{SpecName: "rows", OutputTableKey: "rows_t"},
			"jetrules operator output channel 0 has no name", ""},
	} {
		t.Run(tc.what, func(t *testing.T) {
			pipes, err := validateOneStep(t, TransformationSpec{
				Type: "jetrules",
				JetrulesConfig: &JetrulesSpec{
					ProcessName:    "p",
					OutputChannels: []OutputChannelConfig{tc.channel},
				},
			})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("the step is refused: %v", err)
			}
			ch := pipes[0].Apply[0].JetrulesConfig.OutputChannels[0]
			if ch.Name != tc.wantName || ch.SpecName != "rows" {
				t.Errorf("channel %q of spec %q, want %q of spec %q", ch.Name, ch.SpecName, tc.wantName, "rows")
			}
		})
	}
}

// A site operator's declared channel of type sql is bound to its
// output_table_key at the start, as a built-in operator's is: named after the
// key, of the table's spec. On a node, the registered operator is then handed
// the channel the table's writer drains (outputTableChannel). Until December
// 2026 the channel kept its authored name: one named other than its key was
// handed a channel no writer drained, and the writer failed for want of the
// key's channel; one with no name failed the build.
func TestSiteSqlOutputChannelIsBoundToItsKey(t *testing.T) {
	pipes, err := validateOneStep(t, TransformationSpec{
		Type:          "site_double",
		OutputChannel: OutputChannelConfig{Name: "rows.out", SpecName: "rows"},
		SiteConfig: &SiteOperatorSpec{OutputChannels: []OutputChannelConfig{
			{Type: "sql", OutputTableKey: "rows_t"},
			{Type: "sql", Name: "rows.loaded", SpecName: "rows", OutputTableKey: "rows_t2"},
			// Not of type sql: left as authored, named as its spec, which the
			// built-in operators' validation would refuse.
			{Name: "rows", SpecName: "rows"},
		}},
	})
	if err != nil {
		t.Fatalf("the step is refused: %v", err)
	}
	spec := &pipes[0].Apply[0]
	declared := spec.SiteConfig.OutputChannels
	for i, want := range []string{"rows_t", "rows_t2", "rows"} {
		if declared[i].Name != want || declared[i].SpecName != "rows" {
			t.Errorf("site_config.output_channels[%d] is %q of spec %q, want %q of spec %q",
				i, declared[i].Name, declared[i].SpecName, want, "rows")
		}
	}
	if declared[2].Type != "" {
		t.Errorf("the channel not of type sql was given type %q, want it left as authored", declared[2].Type)
	}

	// On the node: the registry has a channel by each output channel's name, as
	// StartComputePipes registers them, and the registered operator is built.
	var captured *pipesmodel.OperatorArgs
	rig := newSiteTestRig(t).withChannels(t, "rows_t", "rows_t2", "rows").
		withOperators(map[string]SiteOperatorFactory{"site_double": capturingFactory(&captured)})
	if _, err := rig.ctx.BuildPipeTransformationEvaluator(rig.source, nil, nil, spec); err != nil {
		t.Fatalf("building the site operator: %v", err)
	}
	if captured == nil || len(captured.Outputs) != 3 {
		t.Fatalf("the operator was handed %v, want three outputs", captured)
	}
	cfg := bindingTestConfig()
	for i, tbl := range cfg.OutputTables {
		drains, err := rig.registry.outputTableChannel(tbl)
		if err != nil {
			t.Fatalf("table %s: %v", tbl.Key, err)
		}
		if captured.Outputs[i].Channel != drains.Channel {
			t.Errorf("Outputs[%d] is %q, and table %s's writer drains %q: the rows would reach no writer",
				i, captured.Outputs[i].Name, tbl.Key, drains.Name)
		}
	}
}

// A site operator's declared channel of type sql is refused at the start for
// what a built-in's is refused for, naming the operator.
func TestSiteSqlOutputChannelRefusals(t *testing.T) {
	for _, tc := range []struct {
		what    string
		channel OutputChannelConfig
		wantErr string
	}{
		{"no key", OutputChannelConfig{Type: "sql"}, "must provide output_table_key"},
		{"a key naming no table", OutputChannelConfig{Type: "sql", Name: "n", OutputTableKey: "nope"},
			"output_table_key 'nope' which does not exist"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			_, err := validateOneStep(t, TransformationSpec{
				Type:          "site_double",
				OutputChannel: OutputChannelConfig{Name: "rows.out", SpecName: "rows"},
				SiteConfig:    &SiteOperatorSpec{OutputChannels: []OutputChannelConfig{tc.channel}},
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) ||
				!strings.Contains(err.Error(), "site operator 'site_double'") {
				t.Fatalf("error %v, want one naming the site operator and containing %q", err, tc.wantErr)
			}
		})
	}
}
