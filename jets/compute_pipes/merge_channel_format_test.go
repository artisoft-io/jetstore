package compute_pipes

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

// writeStep is a first step writing the stage step s1 through output channel
// out.stage, whose output_channel members are extra (JSON members, a leading
// comma included), and whose partition_writer is given device.
func writeStep(extra, device string) string {
	d := ""
	if device != "" {
		d = `, "partition_writer_config": {"device_writer_type": "` + device + `"}`
	}
	return `{"step_name": "write", "pipes_config": [{"type": "fan_out",
	  "input_channel": {"type": "input", "name": "input_row"},
	  "apply": [{"type": "partition_writer"` + d + `, "output_channel": {"type": "stage", "name": "out.stage",
	    "channel_spec_name": "input_row", "write_step_id": "s1"` + extra + `}}]}]}`
}

// mergeOf is a second step merging its main input with the merge channel whose
// JSON object is mc.
func mergeOf(mc string) string {
	return `{"step_name": "merge", "pipes_config": [{"type": "fan_out",
	  "input_channel": {"type": "stage", "name": "main", "read_step_id": "s0", "merge_channels": [` + mc + `]},
	  "apply": [{"type": "merge", "output_channel": {"name": "main.merged"}}]}]}`
}

// A merge channel is read as csv or headerless_csv only (loadMergeInput): the
// start and the .pc.json save refuse one in another format, its own or its
// schema provider's, and one reading a stage step the document writes as
// parquet, naming the step, the merge channel and the writer. Until
// 2026-12-13 the node failed on the merge channel's first file, after the
// files were listed and downloaded.
func TestAMergeChannelIsReadAsCsvOnly(t *testing.T) {
	const csvWriter = `, "format": "headerless_csv"`
	const parquetWriter = `, "format": "parquet"`
	withSp := func(doc, sp string) string {
		return strings.Replace(doc, `{"cluster_config": {},`, `{"cluster_config": {}, "schema_providers": [`+sp+`],`, 1)
	}
	for what, c := range map[string]struct {
		content string
		refused bool
		names   []string
	}{
		"the stage default": {
			stepsDoc(writeStep("", ""), mergeOf(`{"name": "m", "read_step_id": "s1"}`)), false, nil},
		"csv": {
			stepsDoc(writeStep(csvWriter, ""), mergeOf(`{"name": "m", "read_step_id": "s1", "format": "csv"}`)), false, nil},
		"headerless_csv": {
			stepsDoc(writeStep(csvWriter, ""), mergeOf(`{"name": "m", "read_step_id": "s1", "format": "headerless_csv"}`)), false, nil},
		"parquet": {
			stepsDoc(writeStep(csvWriter, ""), mergeOf(`{"name": "m", "read_step_id": "s9", "format": "parquet"}`)), true,
			[]string{`step_name "merge"`, "'m'", "'main'", "format 'parquet'"}},
		"parquet_select": {
			stepsDoc(writeStep(csvWriter, ""), mergeOf(`{"name": "m", "read_step_id": "s9", "format": "parquet_select"}`)), true,
			[]string{"'m'", "format 'parquet_select'"}},
		"fixed_width": {
			stepsDoc(writeStep(csvWriter, ""), mergeOf(`{"name": "m", "read_step_id": "s9", "format": "fixed_width"}`)), true,
			[]string{"'m'", "format 'fixed_width'"}},
		"parquet from its schema provider": {
			withSp(stepsDoc(writeStep(csvWriter, ""), mergeOf(`{"name": "m", "read_step_id": "s9", "schema_provider": "pq"}`)),
				`{"key": "pq", "type": "default", "format": "parquet"}`), true,
			[]string{"'m'", "format 'parquet'"}},
		"its own format before its schema provider's": {
			withSp(stepsDoc(writeStep(csvWriter, ""), mergeOf(`{"name": "m", "read_step_id": "s9", "schema_provider": "pq", "format": "csv"}`)),
				`{"key": "pq", "type": "default", "format": "parquet"}`), false, nil},
		"a step written as parquet": {
			stepsDoc(writeStep(parquetWriter, "parquet_writer"), mergeOf(`{"name": "m", "read_step_id": "s1"}`)), true,
			[]string{`step_name "merge"`, "'m'", "step 's1'", "'out.stage'", "as parquet"}},
		"a step written by a parquet_writer": {
			stepsDoc(writeStep("", "parquet_writer"), mergeOf(`{"name": "m", "read_step_id": "s1"}`)), true,
			[]string{"step 's1'", "'out.stage'"}},
		"a step written as parquet by its schema provider": {
			withSp(stepsDoc(writeStep(`, "schema_provider": "pq"`, ""), mergeOf(`{"name": "m", "read_step_id": "s1"}`)),
				`{"key": "pq", "type": "default", "format": "parquet"}`), true,
			[]string{"step 's1'", "'out.stage'"}},
		"a step written as parquet by an override": {
			stepsDoc(strings.Replace(writeStep(csvWriter, ""), `"write_step_id": "s1", "format": "headerless_csv"}}`,
				`"write_step_id": "s0", "format": "headerless_csv"}, "conditional_config": [{"when": {"type": "select", "expr": "x"},
				  "then": {"type": "partition_writer", "output_channel": {"type": "stage", "name": "alt.stage",
				  "channel_spec_name": "input_row", "write_step_id": "s1", "format": "parquet"}}}]}`, 1),
				mergeOf(`{"name": "m", "read_step_id": "s1"}`)), true,
			[]string{"step 's1'", "'alt.stage'"}},
		"another step than the one written as parquet": {
			stepsDoc(writeStep(parquetWriter, "parquet_writer"), mergeOf(`{"name": "m", "read_step_id": "s2"}`)), false, nil},
		"a step written as parquet, read from another session": {
			stepsDoc(writeStep(parquetWriter, "parquet_writer"),
				mergeOf(`{"name": "m", "read_step_id": "s1", "read_session_id": "$OTHER_SESSION"}`)), false, nil},
		"a step written as parquet, read through file_key": {
			stepsDoc(writeStep(parquetWriter, "parquet_writer"),
				mergeOf(`{"name": "m", "read_step_id": "s1", "file_key": "stage/x"}`)), false, nil},
	} {
		var cfg ComputePipesConfig
		if err := json.Unmarshal([]byte(c.content), &cfg); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		err := (&CpipesStartup{}).ValidatePipeSpecConfig(&cfg, nil)
		errs := wsvalidate.ErrorsOnly(ValidateConfigDocument(c.content))
		if !c.refused {
			if err != nil || len(errs) > 0 {
				t.Errorf("%s: the start refuses it: %v, the save errors: %+v; want neither", what, err, errs)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: the start does not refuse it", what)
			continue
		}
		for _, name := range c.names {
			if !strings.Contains(err.Error(), name) {
				t.Errorf("%s: the refusal %q does not name %s", what, err, name)
			}
		}
		if len(errs) != 1 || errs[0].Code != "cpipes_config_merge_channel_format" {
			t.Errorf("%s: the save errors %+v, want one cpipes_config_merge_channel_format", what, errs)
		}
	}
}
