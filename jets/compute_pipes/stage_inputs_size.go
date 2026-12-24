package compute_pipes

import (
	"fmt"
	"log"
	"maps"

	"github.com/artisoft-io/jetstore/jets/awsi"
)

// The sharding start sizes the cluster from the main input: the tier of
// cluster_sharding_tiers is chosen by the main input's total size, and the number
// of partitions the reducing steps hash their keys into is the number of shards
// the main input is cut into (ShardFileKeys). A pipeline whose volume is in the
// stage inputs its later steps read, and not in its main input, is sized wrongly
// by that: a main input of a few hundred rows makes one shard, so one partition,
// and a later step reading years of staged history through lookback_periods sorts
// all of it on one node.
//
// cluster_config.size_with_stage_inputs (ClusterSpec.SizeWithStageInputs) adds
// those inputs to the size the cluster is sized from. With it set, the start lists
// every stage channel read through file_key in any step of the pipeline (the input
// channel of its first pipe or one of its merge channels, with or without
// lookback_periods), less the sharding step's own input channel, and adds the size
// of their files:
//
//   - the tier is chosen by the main input's size plus theirs;
//   - the number of partitions is the number of shards the main input is cut into,
//     plus the shards their size makes at the tier's shard size, before
//     multi_step_sharding_thresholds and max_nbr_partitions apply as before.
//
// The main input is cut as before, by the tier's shard size, and total_file_size
// (ClusterShardingInfo.TotalFileSize, the when variables total_file_size_*) stays
// the main input's size. Unset, nothing is listed and every count is the main
// input's, as before.
//
// Two limits:
//   - a channel read through read_step_id, without file_key, is not counted: it is
//     the output of a step of this run, which does not exist when the run starts,
//     and is derived from the inputs that are counted;
//   - the inputs of a step whose when will not select it are counted, since which
//     steps run is not known at the start. A channel read by two steps counts once.
//
// A channel's file key is resolved with the run's env and the addl_env of its step.
// A channel whose key names a variable only a later step sets lists nothing, and
// one whose listing fails is logged: either counts for nothing, so the sizing falls
// back toward the main input's rather than failing a run that would otherwise run.

// The listings ShardFileKeys makes (the main input's folder, and the stage
// inputs here), variables for the tests.
var (
	listS3Objects    = awsi.ListS3Objects
	listStageChannel = ListStageChannel
)

// listStageChannelFn lists the files a stage channel read through file_key reads
// (ListStageChannel).
type listStageChannelFn func(ic *InputChannelConfig, env map[string]any) ([]*awsi.S3Object, error)

// sizingInput is a stage channel read through file_key, with the addl_env of the
// step that reads it.
type sizingInput struct {
	step    string
	ic      *InputChannelConfig
	addlEnv []ConditionalEnvVariable
}

// stageInputKey identifies what a stage channel reads, so that a channel read by
// two steps is listed once.
func stageInputKey(ic *InputChannelConfig) string {
	return fmt.Sprintf("%s|%s|%t|%s", ic.FileKey, ic.LookbackPeriods, ic.LatestSessionOnly, ic.SourceObjectType)
}

// stageInputsOf is every stage channel read through file_key in any step of
// cpConfig, the input channel of its first pipe or a merge channel, once each, less shardingIc, the sharding
// step's input channel, whose files are the main input.
func stageInputsOf(cpConfig *ComputePipesConfig, shardingIc *InputChannelConfig) []sizingInput {
	seen := make(map[string]bool)
	if shardingIc != nil && readsStageByFileKey(shardingIc) {
		seen[stageInputKey(shardingIc)] = true
	}
	var inputs []sizingInput
	add := func(step string, ic *InputChannelConfig, addlEnv []ConditionalEnvVariable) {
		if !readsStageByFileKey(ic) {
			return
		}
		key := stageInputKey(ic)
		if seen[key] {
			return
		}
		seen[key] = true
		inputs = append(inputs, sizingInput{step: step, ic: ic, addlEnv: addlEnv})
	}
	// A step reads its input and merge channels from its first pipe
	// (validateMergeChannelPlacement).
	visit := func(step string, pipes []PipeSpec, addlEnv []ConditionalEnvVariable) {
		if len(pipes) == 0 {
			return
		}
		ic := &pipes[0].InputChannel
		add(step, ic, addlEnv)
		for j := range ic.MergeChannels {
			add(step, &ic.MergeChannels[j], addlEnv)
		}
	}
	for i := range cpConfig.ReducingPipesConfig {
		visit(fmt.Sprintf("%d", i), cpConfig.ReducingPipesConfig[i], nil)
	}
	for i := range cpConfig.ConditionalPipesConfig {
		step := &cpConfig.ConditionalPipesConfig[i]
		name := step.StepName
		if name == "" {
			name = fmt.Sprintf("%d", i)
		}
		visit(name, step.PipesConfig, step.AddlEnv)
	}
	return inputs
}

// stageInputsSizeOf is the size, in bytes, of the files of the stage inputs
// (stageInputsOf) when cpConfig's cluster config sets size_with_stage_inputs, and
// 0, with nothing listed, when it does not. env is the run's env; it is not
// modified.
func stageInputsSizeOf(cpConfig *ComputePipesConfig, shardingIc *InputChannelConfig, env map[string]any,
	list listStageChannelFn) int64 {
	if cpConfig == nil || cpConfig.ClusterConfig == nil || !cpConfig.ClusterConfig.SizeWithStageInputs {
		return 0
	}
	var total int64
	for _, in := range stageInputsOf(cpConfig, shardingIc) {
		channelEnv := maps.Clone(env)
		if channelEnv == nil {
			channelEnv = make(map[string]any)
		}
		if len(in.addlEnv) > 0 {
			if err := ApplyConditionalEnvVars(in.addlEnv, channelEnv); err != nil {
				log.Printf("size_with_stage_inputs: step %s, channel %s: addl_env not applied: %v", in.step, in.ic.Name, err)
			}
		}
		objects, err := list(in.ic, channelEnv)
		if err != nil {
			log.Printf("size_with_stage_inputs: step %s, channel %s (file_key %s): not counted, listing failed: %v",
				in.step, in.ic.Name, in.ic.FileKey, err)
			continue
		}
		var size int64
		for _, obj := range objects {
			if obj != nil && obj.Size > 0 {
				size += obj.Size
			}
		}
		log.Printf("size_with_stage_inputs: step %s, channel %s (file_key %s, lookback_periods %q): %d files, %d bytes",
			in.step, in.ic.Name, in.ic.FileKey, in.ic.LookbackPeriods, len(objects), size)
		total += size
	}
	return total
}

// sizingNodesOf is the number of nodes the partitions are counted from: the shards
// the main input is cut into, plus the shards the stage inputs' size makes at
// shardSize, rounded up.
func sizingNodesOf(nbrShardingNodes int, stageInputsSize, shardSize int64) int {
	if stageInputsSize <= 0 || shardSize <= 0 {
		return nbrShardingNodes
	}
	return nbrShardingNodes + int((stageInputsSize+shardSize-1)/shardSize)
}
