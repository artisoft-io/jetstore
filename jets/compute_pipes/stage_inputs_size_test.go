package compute_pipes

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/jackc/pgx/v5/pgxpool"
)

// sizingPipeline is a pipeline whose sharding step reads a small main input and
// whose later steps read a lookback of staged history and a staged member file,
// one of them twice, and a step's output by read_step_id.
func sizingPipeline(cluster *ClusterSpec) *ComputePipesConfig {
	history := InputChannelConfig{Type: "stage", Name: "history",
		FileConfig: FileConfig{FileKey: "client=$CLIENT/history/${PERIOD_ID}M", LookbackPeriods: "47"}}
	members := InputChannelConfig{Type: "stage", Name: "members", FileConfig: FileConfig{FileKey: "client=$CLIENT/members"}}
	withMerge := history
	withMerge.MergeChannels = []InputChannelConfig{members}
	return &ComputePipesConfig{
		ClusterConfig: cluster,
		ConditionalPipesConfig: []ConditionalPipeSpec{
			{StepName: "shard", PipesConfig: []PipeSpec{{Type: "fan_out",
				InputChannel: InputChannelConfig{Type: "input", Name: "input_row", SchemaProvider: "_main_input_"}}}},
			{StepName: "sort", PipesConfig: []PipeSpec{{Type: "fan_out", InputChannel: InputChannelConfig{
				Type: "stage", Name: "sharded", ReadStepId: "shard"}}}},
			{StepName: "history", PipesConfig: []PipeSpec{{Type: "fan_out", InputChannel: withMerge}}},
			{StepName: "history_again", PipesConfig: []PipeSpec{{Type: "fan_out", InputChannel: history}}},
		},
	}
}

func channelNames(inputs []sizingInput) []string {
	var names []string
	for _, in := range inputs {
		names = append(names, in.step+":"+in.ic.Name)
	}
	return names
}

// Every stage channel read through file_key is listed once, the merge channels
// included; a channel read by read_step_id is not, nor the sharding step's input.
func TestStageInputsOf(t *testing.T) {
	cp := sizingPipeline(&ClusterSpec{})
	got := channelNames(stageInputsOf(cp, &cp.ConditionalPipesConfig[0].PipesConfig[0].InputChannel))
	if want := []string{"history:history", "history:members"}; !slices.Equal(got, want) {
		t.Fatalf("stage inputs %v, want %v", got, want)
	}
	// The sharding step's own channel, when it reads the stage through file_key,
	// is the main input and is not counted again.
	got = channelNames(stageInputsOf(cp, &cp.ConditionalPipesConfig[3].PipesConfig[0].InputChannel))
	if want := []string{"history:members"}; !slices.Equal(got, want) {
		t.Fatalf("stage inputs with history as the main input %v, want %v", got, want)
	}
	// reducing_pipes_config steps are read too.
	red := &ComputePipesConfig{ReducingPipesConfig: [][]PipeSpec{
		{{InputChannel: InputChannelConfig{Type: "input", Name: "input_row"}}},
		{{InputChannel: cp.ConditionalPipesConfig[3].PipesConfig[0].InputChannel}},
	}}
	got = channelNames(stageInputsOf(red, &red.ReducingPipesConfig[0][0].InputChannel))
	if want := []string{"1:history"}; !slices.Equal(got, want) {
		t.Fatalf("reducing stage inputs %v, want %v", got, want)
	}
}

// fakeListings replaces the main input's and the stage channels' listings for
// the test, and records the stage channels listed.
func fakeListings(t *testing.T, main []*awsi.S3Object, stage map[string][]*awsi.S3Object,
	failing map[string]bool) *[]string {
	t.Helper()
	listed := &[]string{}
	oldMain, oldStage := listS3Objects, listStageChannel
	t.Cleanup(func() { listS3Objects, listStageChannel = oldMain, oldStage })
	listS3Objects = func(bucket string, prefix *string) ([]*awsi.S3Object, error) {
		return slices.Clone(main), nil
	}
	listStageChannel = func(_ context.Context, _ *pgxpool.Pool, _ string, ic *InputChannelConfig, env map[string]any) ([]*awsi.S3Object, error) {
		*listed = append(*listed, ic.Name)
		if env["$CLIENT"] != "client_a" {
			t.Errorf("channel %s listed with env %v, want the run's env", ic.Name, env)
		}
		if failing[ic.Name] {
			return nil, fmt.Errorf("listing %s failed", ic.Name)
		}
		return stage[ic.Name], nil
	}
	return listed
}

func objectsOfSize(prefix string, n int, size int64) []*awsi.S3Object {
	objs := make([]*awsi.S3Object, n)
	for i := range objs {
		objs[i] = &awsi.S3Object{Key: fmt.Sprintf("%s/part%03d", prefix, i), Size: size}
	}
	return objs
}

func shardWithSizing(t *testing.T, cluster *ClusterSpec, isMergeFileOnly bool) ShardFileKeyResult {
	t.Helper()
	cp := sizingPipeline(cluster)
	mainSp := &SchemaProviderSpec{Key: "_main_input_", FileConfig: FileConfig{Format: "csv", Compression: "none"},
		Env: map[string]any{"$CLIENT": "client_a"}}
	cp.SchemaProviders = []*SchemaProviderSpec{mainSp}
	envBefore := fmt.Sprint(mainSp.Env)
	result, err := ShardFileKeys(t.Context(), nil, "in/", "s1", cp.ConditionalPipesConfig[0].PipesConfig[0].InputChannel,
		cp, isMergeFileOnly, mainSp)
	if err != nil {
		t.Fatalf("ShardFileKeys: %v", err)
	}
	if fmt.Sprint(mainSp.Env) != envBefore {
		t.Errorf("the run's env was modified: %v, was %s", mainSp.Env, envBefore)
	}
	return result
}

// A main input of one small file makes one shard. Its later steps read 9.5 KB of
// history and 600 bytes of members; at a shard size of 1,000 bytes those make 11
// more shards' worth.
func TestShardFileKeysSizesFromStageInputs(t *testing.T) {
	main := []*awsi.S3Object{{Key: "in/members.csv", Size: 500}}
	stage := map[string][]*awsi.S3Object{
		"history": objectsOfSize("history", 10, 950),
		"members": objectsOfSize("members", 1, 600),
	}
	cluster := func(on bool) *ClusterSpec {
		return &ClusterSpec{DefaultShardSizeBy: 1000, DefaultShardMaxSizeBy: 1000, SizeWithStageInputs: on}
	}

	t.Run("unset, nothing is listed and the count is the main input's", func(t *testing.T) {
		listed := fakeListings(t, main, stage, nil)
		r := shardWithSizing(t, cluster(false), false)
		if len(*listed) != 0 {
			t.Errorf("listed %v, want nothing listed", *listed)
		}
		if r.nbrShardingNodes != 1 || r.clusterShardingInfo.NbrPartitions != 1 || r.clusterShardingInfo.TotalFileSize != 500 {
			t.Errorf("nodes %d, partitions %d, total %d; want 1, 1, 500", r.nbrShardingNodes,
				r.clusterShardingInfo.NbrPartitions, r.clusterShardingInfo.TotalFileSize)
		}
	})

	t.Run("set, the partitions follow the stage inputs", func(t *testing.T) {
		listed := fakeListings(t, main, stage, nil)
		r := shardWithSizing(t, cluster(true), false)
		if want := []string{"history", "members"}; !slices.Equal(*listed, want) {
			t.Errorf("listed %v, want %v", *listed, want)
		}
		// The main input is still one shard, and total_file_size is still its size.
		if r.nbrShardingNodes != 1 || r.clusterShardingInfo.TotalFileSize != 500 || len(r.shardRegistryRows) != 1 {
			t.Errorf("nodes %d, total %d, rows %d; want 1, 500, 1", r.nbrShardingNodes,
				r.clusterShardingInfo.TotalFileSize, len(r.shardRegistryRows))
		}
		// 1 shard of main input + ceil(10,100 / 1,000) = 12.
		if r.clusterShardingInfo.NbrPartitions != 12 || r.clusterShardingInfo.MultiStepSharding != 0 {
			t.Errorf("partitions %d, multi step %d; want 12, 0", r.clusterShardingInfo.NbrPartitions,
				r.clusterShardingInfo.MultiStepSharding)
		}
	})

	t.Run("set, max_nbr_partitions still caps the count", func(t *testing.T) {
		fakeListings(t, main, stage, nil)
		c := cluster(true)
		c.MaxNbrPartitions = 5
		r := shardWithSizing(t, c, false)
		if r.clusterShardingInfo.NbrPartitions != 5 {
			t.Errorf("partitions %d, want 5", r.clusterShardingInfo.NbrPartitions)
		}
	})

	t.Run("set, multi_step_sharding_thresholds applies to the count", func(t *testing.T) {
		fakeListings(t, main, stage, nil)
		c := cluster(true)
		c.MultiStepShardingThresholds = 10
		r := shardWithSizing(t, c, false)
		// 12 nodes >= 10: sqrt(12) + 1 = 4.
		if r.clusterShardingInfo.NbrPartitions != 4 || r.clusterShardingInfo.MultiStepSharding != 1 {
			t.Errorf("partitions %d, multi step %d; want 4, 1", r.clusterShardingInfo.NbrPartitions,
				r.clusterShardingInfo.MultiStepSharding)
		}
	})

	t.Run("set, a channel whose listing fails counts for nothing", func(t *testing.T) {
		fakeListings(t, main, stage, map[string]bool{"members": true})
		r := shardWithSizing(t, cluster(true), false)
		// 1 + ceil(9,500 / 1,000) = 11.
		if r.clusterShardingInfo.NbrPartitions != 11 {
			t.Errorf("partitions %d, want 11", r.clusterShardingInfo.NbrPartitions)
		}
	})

	t.Run("set, a pipeline that only merges files lists nothing", func(t *testing.T) {
		listed := fakeListings(t, main, stage, nil)
		r := shardWithSizing(t, cluster(true), true)
		if len(*listed) != 0 || r.clusterShardingInfo.NbrPartitions != 1 {
			t.Errorf("listed %v, partitions %d; want nothing listed and 1", *listed, r.clusterShardingInfo.NbrPartitions)
		}
	})
}

// The tier is chosen by the main input's size plus the stage inputs': 1 KB of main
// input and 20 MiB of history select the tier from 10 MB, whose shard size is 5 MiB.
func TestShardFileKeysTierFromStageInputs(t *testing.T) {
	main := []*awsi.S3Object{{Key: "in/members.csv", Size: 1024}}
	stage := map[string][]*awsi.S3Object{"history": objectsOfSize("history", 20, mib)}
	cluster := func(on bool) *ClusterSpec {
		return &ClusterSpec{SizeWithStageInputs: on, ClusterShardingTiers: []ClusterShardingSpec{
			{WhenTotalSizeGe: 10, ShardSizeBy: 5 * mib, ShardMaxSizeBy: 5 * mib, MaxNbrPartitions: 50},
			{WhenTotalSizeGe: 0, ShardSizeBy: mib, ShardMaxSizeBy: mib, MaxNbrPartitions: 2},
		}}
	}
	for _, c := range []struct {
		on             bool
		wantShardSize  float64
		wantPartitions int
	}{
		{false, mib, 1},
		// 1 shard of main input + 20 MiB / 5 MiB = 5, under the tier's cap of 50.
		{true, 5 * mib, 5},
	} {
		fakeListings(t, main, stage, nil)
		r := shardWithSizing(t, cluster(c.on), false)
		if r.clusterSpec.ShardSizeBy != c.wantShardSize || r.clusterShardingInfo.NbrPartitions != c.wantPartitions {
			t.Errorf("size_with_stage_inputs %t: shard size %.0f, partitions %d; want %.0f, %d", c.on,
				r.clusterSpec.ShardSizeBy, r.clusterShardingInfo.NbrPartitions, c.wantShardSize, c.wantPartitions)
		}
	}
}

// Unset, the sizing is the main input's for every shape of cluster config: the
// counts are those the start gave before the option existed, and nothing is
// listed whatever the pipeline reads.
func TestShardFileKeysUnchangedWithoutTheOption(t *testing.T) {
	stage := map[string][]*awsi.S3Object{"history": objectsOfSize("history", 40, mib)}
	for _, c := range []struct {
		name    string
		main    []*awsi.S3Object
		cluster ClusterSpec
		want    ClusterShardingInfo
		nodes   int
	}{
		{"one small file", []*awsi.S3Object{{Key: "in/a", Size: 500}},
			ClusterSpec{DefaultShardSizeBy: 1000, DefaultShardMaxSizeBy: 1000},
			ClusterShardingInfo{TotalFileSize: 500, NbrPartitions: 1}, 1},
		{"seven files", objectsOfSize("in", 7, 900),
			ClusterSpec{DefaultShardSizeBy: 1000, DefaultShardMaxSizeBy: 1000},
			ClusterShardingInfo{TotalFileSize: 6300, NbrPartitions: 7}, 7},
		{"capped", objectsOfSize("in", 7, 900),
			ClusterSpec{DefaultShardSizeBy: 1000, DefaultShardMaxSizeBy: 1000, MaxNbrPartitions: 3},
			ClusterShardingInfo{TotalFileSize: 6300, NbrPartitions: 3, MaxNbrPartitions: 3}, 7},
		{"multi step", objectsOfSize("in", 9, 900),
			ClusterSpec{DefaultShardSizeBy: 1000, DefaultShardMaxSizeBy: 1000, MultiStepShardingThresholds: 4},
			ClusterShardingInfo{TotalFileSize: 8100, NbrPartitions: 4, MultiStepSharding: 1}, 9},
	} {
		listed := fakeListings(t, c.main, stage, nil)
		cluster := c.cluster
		r := shardWithSizing(t, &cluster, false)
		if len(*listed) != 0 {
			t.Errorf("%s: listed %v, want nothing", c.name, *listed)
		}
		if !reflect.DeepEqual(*r.clusterShardingInfo, c.want) || r.nbrShardingNodes != c.nodes {
			t.Errorf("%s: %+v with %d nodes, want %+v with %d", c.name, *r.clusterShardingInfo, r.nbrShardingNodes,
				c.want, c.nodes)
		}
	}
}

func TestSizingNodesOf(t *testing.T) {
	for _, c := range []struct {
		nodes     int
		stage, sz int64
		wantNodes int
	}{
		{1, 0, 1000, 1},
		{1, 1, 1000, 2},
		{1, 1000, 1000, 2},
		{1, 1001, 1000, 3},
		{3, 5000, 1000, 8},
		{3, 5000, 0, 3},
	} {
		if got := sizingNodesOf(c.nodes, c.stage, c.sz); got != c.wantNodes {
			t.Errorf("sizingNodesOf(%d, %d, %d) = %d, want %d", c.nodes, c.stage, c.sz, got, c.wantNodes)
		}
	}
}
