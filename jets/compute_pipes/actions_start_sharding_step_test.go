package compute_pipes

import (
	"encoding/json"
	"strings"
	"testing"
)

// Two sharding steps reading the main input through channels of their own: the
// first runs when the input is larger than 1 GiB, the second otherwise. Each
// sets $STEP in its addl_env.
const twoShardingStepsJson = `{
	"conditional_pipes_config": [
		{"step_name": "large",
		 "when": {"lhs": {"type": "select", "expr": "total_file_size_gb"}, "op": ">", "rhs": {"type": "value", "expr": "1.0"}},
		 "addl_env": [{"else_expr": [{"name": "$STEP", "type": "value", "expr": "'large'"}]}],
		 "pipes_config": [{"type": "fan_out", "input_channel": {"name": "large_in", "type": "input"}}]},
		{"step_name": "small",
		 "addl_env": [{"else_expr": [{"name": "$STEP_SMALL", "type": "value", "expr": "'small'"}]}],
		 "pipes_config": [{"type": "fan_out", "input_channel": {"name": "small_in", "type": "input"}}]}
	]
}`

const gib = int64(1024 * 1024 * 1024)

// planBySize is a planner that finds sizes[ic.Name] bytes in the channel ic and
// records the channels it was asked to plan. The plan's first key names the
// channel planned.
func planBySize(sizes map[string]int64, planned *[]string) func(ic InputChannelConfig) (ShardFileKeyResult, error) {
	return func(ic InputChannelConfig) (ShardFileKeyResult, error) {
		*planned = append(*planned, ic.Name)
		return ShardFileKeyResult{
			clusterShardingInfo: &ClusterShardingInfo{TotalFileSize: sizes[ic.Name], NbrPartitions: 4},
			nbrShardingNodes:    4,
			firstKey:            ic.Name,
			clusterSpec:         &ClusterShardingSpec{},
		}, nil
	}
}

func twoShardingSteps(t *testing.T) *ComputePipesConfig {
	t.Helper()
	var cpConfig ComputePipesConfig
	if err := json.Unmarshal([]byte(twoShardingStepsJson), &cpConfig); err != nil {
		t.Fatal(err)
	}
	return &cpConfig
}

// A step whose when reads the size of the input is planned with its own input
// channel. Until 2026-11-29 the start selected a step before the sizes were set,
// planned the sharding of that step's channel, then selected again with the
// sizes: here it planned the second step's channel and ran the first.
func TestTheShardingStepThatRunsIsTheOnePlanned(t *testing.T) {
	cpConfig := twoShardingSteps(t)
	env := map[string]any{"$CLIENT": "c"}
	var planned []string
	pipeConfig, stepId, shardResult, err := selectShardingStep(cpConfig, env, &SchemaProviderSpec{},
		planBySize(map[string]int64{"large_in": 2 * gib, "small_in": 2 * gib}, &planned))
	if err != nil {
		t.Fatal(err)
	}
	if stepId != 0 || pipeConfig[0].InputChannel.Name != "large_in" {
		t.Fatalf("selected step %d, want the step for a large input", stepId)
	}
	if shardResult.firstKey != "large_in" {
		t.Errorf("planned %q, ran large_in (plans: %v)", shardResult.firstKey, planned)
	}
	if env["total_file_size_bytes"] != 2*gib || env["nbr_partitions"] != 4 {
		t.Errorf("env holds the sizes %v and %v, want those of the plan", env["total_file_size_bytes"], env["nbr_partitions"])
	}
	// The env is the selected step's: the addl_env of a step only peeked at is not left in it.
	if env["$STEP"] != "large" || env["$STEP_SMALL"] != nil || env["$CLIENT"] != "c" {
		t.Errorf("env %v, want the selected step's addl_env only", env)
	}
}

// A step 0 with no when, which every deployed sharding step is, is planned once
// with its channel, as before.
func TestAShardingStepWithNoWhenIsPlannedOnce(t *testing.T) {
	cpConfig := twoShardingSteps(t)
	cpConfig.ConditionalPipesConfig[0].When = nil
	env := map[string]any{}
	var planned []string
	_, stepId, shardResult, err := selectShardingStep(cpConfig, env, &SchemaProviderSpec{},
		planBySize(map[string]int64{"large_in": 10}, &planned))
	if err != nil {
		t.Fatal(err)
	}
	if stepId != 0 || shardResult.firstKey != "large_in" || len(planned) != 1 {
		t.Errorf("step %d, planned %v, want step 0 planned once", stepId, planned)
	}
	if env["$STEP"] != "large" || env["total_file_size_bytes"] != int64(10) {
		t.Errorf("env %v", env)
	}
}

// When the sizes of each step's input select the other step, no step can be
// planned with its own input, and the start fails saying so.
func TestAShardingSelectionThatDoesNotSettleFails(t *testing.T) {
	cpConfig := twoShardingSteps(t)
	var planned []string
	_, _, _, err := selectShardingStep(cpConfig, map[string]any{}, &SchemaProviderSpec{},
		planBySize(map[string]int64{"large_in": 0, "small_in": 2 * gib}, &planned))
	if err == nil || !strings.Contains(err.Error(), `"large"`) || !strings.Contains(err.Error(), `"small"`) {
		t.Fatalf("got %v (plans: %v), want a configuration error naming both steps", err, planned)
	}
}
