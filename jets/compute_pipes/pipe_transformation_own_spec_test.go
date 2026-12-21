package compute_pipes

import (
	"encoding/json"
	"sync"
	"testing"
)

// ownSpecTestRig is a builder over one channel of the infer operators' test
// columns, whose source carries a domain key, so that a group_by builds too.
func ownSpecTestRig(t *testing.T) (*BuilderContext, *InputChannel) {
	t.Helper()
	columnsMap := ollamaTestColumnsMap()
	channelSpec := &ChannelSpec{Name: "claims", Columns: ollamaTestColumns}
	channelSpec.SetColumnsMap(&columnsMap)
	registry := &ChannelRegistry{
		ComputeChannels: map[string]*Channel{
			"claims.out": {Name: "claims.out", Channel: make(chan []any, 8),
				Columns: &columnsMap, Config: channelSpec},
		},
		ClosedChannels: make(map[string]bool),
	}
	dk, err := ParseDomainKeyInfo("claims", "claim_id")
	if err != nil {
		t.Fatal(err)
	}
	source := &InputChannel{Name: "claims.in", Columns: &columnsMap, Config: channelSpec, DomainKeySpec: dk}
	ctx := &BuilderContext{
		cpConfig:        &ComputePipesConfig{ClusterConfig: &ClusterSpec{}},
		channelRegistry: registry,
		done:            make(chan struct{}),
		errCh:           make(chan error, 10),
		env:             make(map[string]any),
	}
	return ctx, source
}

// Building an operator leaves the spec of the configuration as it was: every
// build works on its own copy (ownTransformationSpec). A splitter builds its
// operators once per partition, concurrently and from the one spec, so each
// operator here is built twice at once, which is also how -race sees a write.
//
// Until 2026-12-20 the constructors wrote to the shared spec: group_by forced
// new_record, the infer operators filled in their defaults, and embed prepended
// its vector mapping once per build.
func TestBuildingAnOperatorLeavesItsSpecAsItWas(t *testing.T) {
	stand := &OllamaServerSpec{Url: "http://stand-in:11434"}
	out := OutputChannelConfig{Name: "claims.out", SpecName: "claims"}
	cases := []TransformationSpec{
		{Type: "group_by", OutputChannel: out, GroupByConfig: &GroupBySpec{DomainKey: "claims"}},
		{Type: "embed", OutputChannel: out, EmbedConfig: &EmbedSpec{
			Model: "nomic-embed-text", VectorColumn: "claim_category", Server: stand,
			InferCommonSpec: InferCommonSpec{PromptTemplate: "{{diagnosis}}"}}},
		{Type: "ollama", OutputChannel: out, OllamaConfig: &OllamaSpec{
			Model: "test-model", Server: stand,
			InferCommonSpec: InferCommonSpec{PromptTemplate: "Classify {{claim_id}}: {{diagnosis}}",
				OutputMapping: []InferMappingSpec{{Column: "claim_category", Path: "category"}}}}},
		{Type: "vllm", OutputChannel: out, VllmConfig: &VllmSpec{
			Model: "Qwen/Qwen2.5-7B-Instruct", Server: &OllamaServerSpec{Url: "http://stand-in:8000"},
			InferCommonSpec: InferCommonSpec{PromptTemplate: "Classify {{claim_id}}: {{diagnosis}}",
				OutputMapping: []InferMappingSpec{{Column: "claim_category", Path: "category"}}}}},
	}
	for i := range cases {
		spec := &cases[i]
		t.Run(spec.Type, func(t *testing.T) {
			ctx, source := ownSpecTestRig(t)
			before, err := json.Marshal(spec)
			if err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			pipes := make([]PipeTransformationEvaluator, 2)
			errs := make([]error, 2)
			for p := range pipes {
				wg.Go(func() {
					pipes[p], errs[p] = ctx.BuildPipeTransformationEvaluator(source, nil, nil, spec)
				})
			}
			wg.Wait()
			for p := range pipes {
				if errs[p] != nil {
					t.Fatalf("build %d: %v", p, errs[p])
				}
				pipes[p].Finally()
			}
			after, err := json.Marshal(spec)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Errorf("building %s changed its spec:\nbefore %s\nafter  %s", spec.Type, before, after)
			}
		})
	}
}

// The copy is the operator's: what its constructor forces or defaults is on
// the copy, and the configs it does not write to are the configuration's own.
func TestOwnTransformationSpecCopiesWhatTheConstructorsWrite(t *testing.T) {
	spec := &TransformationSpec{
		Type:          "embed",
		OutputChannel: OutputChannelConfig{Name: "out"},
		EmbedConfig: &EmbedSpec{InferCommonSpec: InferCommonSpec{
			OutputMapping: []InferMappingSpec{{Column: "c"}}}},
		GroupByConfig: &GroupBySpec{DomainKey: "k"},
	}
	own := ownTransformationSpec(spec)
	own.NewRecord = true
	own.OutputChannel.FileName = "f"
	own.EmbedConfig.KeepAlive = "1m"
	own.EmbedConfig.OutputMapping[0].Source = "response"
	if spec.NewRecord || spec.OutputChannel.FileName != "" || spec.EmbedConfig.KeepAlive != "" ||
		spec.EmbedConfig.OutputMapping[0].Source != "" {
		t.Errorf("a write to the copy reached the configuration: %+v", spec)
	}
	if own.GroupByConfig != spec.GroupByConfig {
		t.Errorf("a config no constructor writes to was copied")
	}
	if ownTransformationSpec(nil) != nil {
		t.Errorf("the copy of no spec is not nil")
	}
}
