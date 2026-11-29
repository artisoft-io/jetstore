package compute_pipes

import "testing"

// The sharding start splits the files of the channel the sharding step's nodes
// read, by that channel's format and compression as the nodes resolve them: the
// channel's own, else those of the schema provider it names, else a stage
// channel's defaults (headerless_csv, snappy), as ValidatePipeSpecConfig applies
// them. Until 2026-11-29 it took the format from the main input's schema
// provider, which the start syncs with step 0's input channel only, so:
//
//   - when step 0 carries a when that does not hold and a later step is the
//     sharding step, that step's channel was split by the main input's format;
//   - a stage channel with no format anywhere was split as no format (one shard
//     per file) while its nodes read it as headerless_csv.
func TestTheShardingStartReadsTheChannelsFormat(t *testing.T) {
	mainSp := &SchemaProviderSpec{Key: "_main_input_", FileConfig: FileConfig{Format: "csv", Compression: "none"}}
	stageSp := &SchemaProviderSpec{Key: "stage_sp", FileConfig: FileConfig{Format: "parquet"}}
	cpConfig := &ComputePipesConfig{SchemaProviders: []*SchemaProviderSpec{mainSp, stageSp}}
	for _, c := range []struct {
		name                        string
		ic                          InputChannelConfig
		sp                          *SchemaProviderSpec
		wantFormat, wantCompression string
	}{
		// Step 0, synced with the main input's schema provider by the start.
		{"step 0's input channel", InputChannelConfig{Type: "input", SchemaProvider: "_main_input_",
			FileConfig: FileConfig{Format: "csv", Compression: "none"}}, mainSp, "csv", "none"},
		{"step 0's stage channel", InputChannelConfig{Type: "stage", SchemaProvider: "_main_input_",
			FileConfig: FileConfig{Format: "csv", Compression: "none"}}, mainSp, "csv", "none"},
		// A later step: its channel's own format, else its schema provider's.
		{"a later step's stage channel with its own format", InputChannelConfig{Type: "stage",
			FileConfig: FileConfig{Format: "fixed_width", Compression: "none"}}, mainSp, "fixed_width", "none"},
		{"a later step's stage channel naming a schema provider", InputChannelConfig{Type: "stage",
			SchemaProvider: "stage_sp"}, mainSp, "parquet", "snappy"},
		{"a later step's stage channel with no format anywhere", InputChannelConfig{Type: "stage"},
			mainSp, "headerless_csv", "snappy"},
		// A schema provider with no format, on a stage channel.
		{"a stage channel whose schema provider has no format", InputChannelConfig{Type: "stage",
			SchemaProvider: "_main_input_"}, &SchemaProviderSpec{Key: "_main_input_"}, "headerless_csv", "snappy"},
	} {
		cp := cpConfig
		if c.sp != mainSp {
			cp = &ComputePipesConfig{SchemaProviders: []*SchemaProviderSpec{c.sp}}
		}
		format, compression := shardingFileSettingsOf(&c.ic, cp, c.sp)
		if format != c.wantFormat || compression != c.wantCompression {
			t.Errorf("%s: format %q, compression %q; want %q, %q", c.name, format, compression, c.wantFormat, c.wantCompression)
		}
	}
}
