package compute_pipes

import "fmt"

// Where a merge channel may be read, and what a splitter may read. Both checks
// read the document and nothing else, so the start makes them before any step
// (ValidatePipeSpecConfig), the sharding start before it assigns a file to a
// shard (ShardFileKeys), and the .pc.json save refuses what they refuse
// (configDocumentChecks). Added 2026-11-29.

// documentStep is a step of the document, with its name as a message gives it
// and whether it may be the sharding step.
type documentStep struct {
	name        string
	pipes       []PipeSpec
	maySharding bool
}

// documentSteps returns the steps of the document that a start selects from:
// reducing_pipes_config, whose first step is the sharding step, or
// conditional_pipes_config, whose sharding step is the first whose when holds
// (GetComputePipes). Nothing here evaluates a when, so every step that only
// steps with a when precede may be the sharding step: step 0, and the steps
// after it while each step before carries a when.
func documentSteps(cpConfig *ComputePipesConfig) []documentStep {
	var steps []documentStep
	for i := range cpConfig.ReducingPipesConfig {
		steps = append(steps, documentStep{fmt.Sprintf("reducing_pipes_config[%d]", i),
			cpConfig.ReducingPipesConfig[i], i == 0})
	}
	if len(steps) > 0 {
		// GetComputePipes reads reducing_pipes_config when it has steps.
		return steps
	}
	maySharding := true
	for i := range cpConfig.ConditionalPipesConfig {
		c := &cpConfig.ConditionalPipesConfig[i]
		steps = append(steps, documentStep{fmt.Sprintf("conditional_pipes_config[%d] (step_name %q)", i, c.StepName),
			c.PipesConfig, maySharding})
		maySharding = maySharding && c.When != nil
	}
	return steps
}

// validateMergeChannelPlacement refuses a merge channel where a merge is not
// defined. A node reads merge channels from its step's first pipe only (pipe 0's
// input channel): every reader of them, from the file listing to the merge and
// jetrules operators, reads PipesConfig[0]. So it refuses:
//
//   - a merge channel on any later pipe, which nothing would read: its files
//     would not be listed, and a merge operator in that pipe would merge only
//     the merge channels of pipe 0. Refused since 2026-11-29; until then it
//     was ignored.
//   - on pipe 0 of the sharding step, or of a step that may be it. The sharding start splits
//     the main input's files across nodes by size, not by key, so no node holds
//     every row of a key, and a merge channel's files would be split the same
//     way and numbered on their own. A step after the sharding step reads each
//     merge channel by the same partition (jets_partition) as its main input,
//     which the step before wrote by key.
//   - on pipe 0 when it is a splitter. A splitter builds its operators once per split
//     value (startSplitterChannelHandler), and a node reads each merge channel
//     into one channel, so each split's merge would take some of the merge
//     channel's rows and none would see them all.
//
// A merge channel on pipe 0, a fan_out, of a step after the sharding step stays
// valid when a later pipe of the step is a splitter: that splitter reads another
// channel, and only pipe 0's operators read the merge channels.
func validateMergeChannelPlacement(cpConfig *ComputePipesConfig) error {
	for _, step := range documentSteps(cpConfig) {
		for i := 1; i < len(step.pipes); i++ {
			if ic := &step.pipes[i].InputChannel; len(ic.MergeChannels) > 0 {
				return fmt.Errorf("configuration error: %s, pipe %d's input_channel '%s' has merge channel '%s': "+
					"a step reads merge channels on its first pipe only (pipe 0), so this one would be read by "+
					"nothing; put the merge channels and the merge operator in pipe 0", step.name, i, ic.Name,
					ic.MergeChannels[0].Name)
			}
		}
		if len(step.pipes) == 0 || len(step.pipes[0].InputChannel.MergeChannels) == 0 {
			continue
		}
		ic := &step.pipes[0].InputChannel
		if step.maySharding {
			return fmt.Errorf("configuration error: %s, input_channel '%s' has merge channel '%s', and this step "+
				"is the sharding step, or is when each step before it has a when that does not hold: the "+
				"sharding step splits its input by size, not by key, so a merge there is not defined; "+
				"merge in a step after the sharding step", step.name, ic.Name, ic.MergeChannels[0].Name)
		}
		if step.pipes[0].Type == "splitter" {
			return fmt.Errorf("configuration error: %s, pipe 0 is a splitter whose input_channel '%s' has "+
				"merge channel '%s': a splitter runs its operators once per split value, and each would read "+
				"part of the merge channel; merge in a fan_out and split its output in a later pipe",
				step.name, ic.Name, ic.MergeChannels[0].Name)
		}
	}
	return nil
}

// validateSplitterInputs refuses a splitter whose input channel carries grouped
// rows: one that declares has_grouped_rows, or that reads the output channel of
// a group_by or merge operator of its step (a conditional_config override that
// makes an operator one of them included). Each record of such a channel is a
// bundle, a list of rows, and a splitter reads a record as one row: the position
// of its column, or of its shard_on key, is taken in the bundle, so its split
// value is the bundle's n-th row, or the read fails when the bundle has fewer
// rows. Either way the split is not by a value of the rows, and the bundles of
// a key need not reach the same partition. A splitter with only default_splitter_value
// does not read the record, and is refused all the same: it has nothing to
// split.
func validateSplitterInputs(cpConfig *ComputePipesConfig) error {
	for _, step := range documentSteps(cpConfig) {
		grouped := make(map[string]string)
		for i := range step.pipes {
			for j := range step.pipes[i].Apply {
				spec := &step.pipes[i].Apply[j]
				if groupsRows(spec.Type) {
					grouped[spec.OutputChannel.Name] = spec.Type
				}
				for _, conditional := range spec.ConditionalConfig {
					if conditional == nil || !groupsRows(conditional.Then.Type) {
						continue
					}
					// an override writes to its own output_channel, or to its host's
					name := conditional.Then.OutputChannel.Name
					if name == "" {
						name = spec.OutputChannel.Name
					}
					grouped[name] = conditional.Then.Type
				}
			}
		}
		for i := range step.pipes {
			if step.pipes[i].Type != "splitter" {
				continue
			}
			ic := &step.pipes[i].InputChannel
			what := ""
			switch op, ok := grouped[ic.Name]; {
			case ic.HasGroupedRows:
				what = "has_grouped_rows"
			case ok && ic.Name != "":
				what = fmt.Sprintf("the output of a %s operator", op)
			default:
				continue
			}
			return fmt.Errorf("configuration error: %s, pipe %d is a splitter whose input_channel '%s' carries "+
				"grouped rows (%s): a splitter reads each record as one row, and each record of that channel is "+
				"a bundle of rows; split the rows before they are grouped", step.name, i, ic.Name, what)
		}
	}
	return nil
}

// groupsRows reports whether an operator's output records are bundles of rows.
func groupsRows(operator string) bool {
	return operator == "group_by" || operator == "merge"
}
