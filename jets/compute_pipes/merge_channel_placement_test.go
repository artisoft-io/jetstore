package compute_pipes

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

// stepsDoc is a document of conditional steps, each given as its JSON object.
func stepsDoc(steps ...string) string {
	return `{"cluster_config": {}, "conditional_pipes_config": [` + strings.Join(steps, ",") + `]}`
}

const (
	// a step that reads a stage channel, with no merge channel
	plainStep = `{"step_name": "plain", "pipes_config": [{"type": "fan_out",
	  "input_channel": {"type": "stage", "name": "in", "read_step_id": "s"}, "apply": []}]}`
	// the same, behind a when
	whenStep = `{"step_name": "maybe", "when": {"type": "select", "expr": "multi_step_sharding"},
	  "pipes_config": [{"type": "fan_out", "input_channel": {"type": "stage", "name": "in", "read_step_id": "s"}, "apply": []}]}`
	// a fan_out merging its main input with a merge channel, its jetrules
	// output split by a later pipe: the shape of a merge step in use
	mergeStep = `{"step_name": "merge", "pipes_config": [
	  {"type": "fan_out", "input_channel": {"type": "stage", "name": "main", "read_step_id": "a",
	     "merge_channels": [{"name": "other", "read_step_id": "b"}]},
	   "apply": [{"type": "merge", "output_channel": {"name": "main.merged"}}]},
	  {"type": "fan_out", "input_channel": {"name": "main.merged", "has_grouped_rows": true},
	   "apply": [{"type": "jetrules", "output_channel": {"name": "x"}}]},
	  {"type": "splitter", "input_channel": {"name": "out"}, "splitter_config": {"column": "k"},
	   "apply": [{"type": "partition_writer", "output_channel": {"name": "w"}}]}]}`
	// a merge channel on the second pipe, which no reader reads
	laterPipeMergeStep = `{"step_name": "late merge", "pipes_config": [
	  {"type": "fan_out", "input_channel": {"type": "stage", "name": "main", "read_step_id": "a"},
	   "apply": [{"type": "map_record", "output_channel": {"name": "main.out"}}]},
	  {"type": "fan_out", "input_channel": {"name": "main.out", "merge_channels": [{"name": "other", "read_step_id": "b"}]},
	   "apply": [{"type": "merge", "output_channel": {"name": "main.merged"}}]}]}`
	// a splitter at pipe 0 reading the merge channels
	splitterMergeStep = `{"step_name": "split merge", "pipes_config": [
	  {"type": "splitter", "input_channel": {"type": "stage", "name": "main", "read_step_id": "a",
	     "merge_channels": [{"name": "other", "read_step_id": "b"}]}, "splitter_config": {"column": "k"},
	   "apply": [{"type": "merge", "output_channel": {"name": "main.merged"}}]}]}`
)

// splitterOn is a step whose second pipe is a splitter reading channel, its
// input_channel's has_grouped_rows set to grouped, and whose first pipe's
// operator is op, writing to main.out.
func splitterOn(op, channel string, grouped bool) string {
	g := ""
	if grouped {
		g = `, "has_grouped_rows": true`
	}
	return `{"step_name": "split", "pipes_config": [
	  {"type": "fan_out", "input_channel": {"type": "stage", "name": "main", "read_step_id": "a"},
	   "apply": [{"type": "` + op + `", "output_channel": {"name": "main.out"}}]},
	  {"type": "splitter", "input_channel": {"name": "` + channel + `"` + g + `}, "splitter_config": {"column": "k"},
	   "apply": [{"type": "partition_writer", "output_channel": {"name": "w"}}]}]}`
}

// Where a merge channel may be read and what a splitter may read: the start
// refuses each case, naming the step and the channel, and the .pc.json save
// refuses exactly what the start does, under its own code.
func TestMergeChannelsAndSplittersAreRefusedWhereNotDefined(t *testing.T) {
	for what, c := range map[string]struct {
		content string
		code    string   // "" when the document is valid
		names   []string // in the start's refusal
	}{
		"a merge step after the sharding step, a splitter in a later pipe": {
			stepsDoc(plainStep, mergeStep), "", nil},
		"a merge channel on the first step": {
			stepsDoc(mergeStep, plainStep), "cpipes_config_merge_channel",
			[]string{`conditional_pipes_config[0] (step_name "merge")`, "'main'", "'other'"}},
		"a merge channel on a step that only steps with a when precede": {
			stepsDoc(whenStep, mergeStep), "cpipes_config_merge_channel",
			[]string{`conditional_pipes_config[1] (step_name "merge")`, "'other'"}},
		"a merge channel after a step with no when, behind one with a when": {
			stepsDoc(whenStep, plainStep, mergeStep), "", nil},
		"a merge channel on the first step of reducing_pipes_config": {
			`{"cluster_config": {}, "reducing_pipes_config": [[{"type": "fan_out",
			  "input_channel": {"type": "input", "name": "input_row", "merge_channels": [{"name": "other"}]}, "apply": []}]]}`,
			"cpipes_config_merge_channel", []string{"reducing_pipes_config[0]", "'other'"}},
		"a splitter reading the merge channels": {
			stepsDoc(plainStep, splitterMergeStep), "cpipes_config_merge_channel",
			[]string{`step_name "split merge"`, "pipe 0 is a splitter", "'other'"}},
		"a merge channel on a later pipe of a step after the sharding step": {
			stepsDoc(plainStep, laterPipeMergeStep), "cpipes_config_merge_channel",
			[]string{`step_name "late merge"`, "pipe 1", "'main.out'", "'other'"}},
		"a merge channel on a later pipe of the sharding step": {
			stepsDoc(laterPipeMergeStep, plainStep), "cpipes_config_merge_channel",
			[]string{`conditional_pipes_config[0] (step_name "late merge")`, "pipe 1", "'other'"}},
		"a merge channel on a later pipe of reducing_pipes_config": {
			`{"cluster_config": {}, "reducing_pipes_config": [[{"type": "fan_out",
			  "input_channel": {"type": "input", "name": "input_row"}, "apply": []}], [{"type": "fan_out",
			  "input_channel": {"type": "input", "name": "input_row"}, "apply": [{"type": "map_record", "output_channel": {"name": "a"}}]},
			  {"type": "fan_out", "input_channel": {"name": "a", "merge_channels": [{"name": "other"}]}, "apply": []}]]}`,
			"cpipes_config_merge_channel", []string{"reducing_pipes_config[1]", "pipe 1", "'a'", "'other'"}},
		"a splitter on a channel that declares grouped rows": {
			stepsDoc(plainStep, splitterOn("map_record", "main.out", true)), "cpipes_config_splitter_input",
			[]string{`step_name "split"`, "pipe 1", "'main.out'", "has_grouped_rows"}},
		"a splitter on a group_by's output": {
			stepsDoc(plainStep, splitterOn("group_by", "main.out", false)), "cpipes_config_splitter_input",
			[]string{"'main.out'", "group_by"}},
		"a splitter on a merge operator's output": {
			stepsDoc(plainStep, splitterOn("merge", "main.out", false)), "cpipes_config_splitter_input",
			[]string{"'main.out'", "merge operator"}},
		"a splitter on a map_record's output": {
			stepsDoc(plainStep, splitterOn("map_record", "main.out", false)), "", nil},
		"a splitter on another channel than the group_by's": {
			stepsDoc(plainStep, splitterOn("group_by", "other.out", false)), "", nil},
		"a splitter on an override's group_by output": {
			stepsDoc(plainStep, strings.Replace(splitterOn("map_record", "main.out", false),
				`"output_channel": {"name": "main.out"}}`,
				`"output_channel": {"name": "main.out"}, "conditional_config": [{"when": {"type": "select", "expr": "x"},
				  "then": {"type": "group_by"}}]}`, 1)),
			"cpipes_config_splitter_input", []string{"'main.out'", "group_by"}},
	} {
		var cfg ComputePipesConfig
		if err := json.Unmarshal([]byte(c.content), &cfg); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		err := (&CpipesStartup{}).ValidatePipeSpecConfig(&cfg, nil)
		errs := wsvalidate.ErrorsOnly(ValidateConfigDocument(c.content))
		if c.code == "" {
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
		if len(errs) != 1 || errs[0].Code != c.code || errs[0].Message != "the pipeline cannot start: "+err.Error() {
			t.Errorf("%s: the save errors %+v, want one %s with the start's message", what, errs, c.code)
		}
	}
}
