package compute_pipes

import "slices"

// ownTransformationSpec returns the copy of spec that one build of its
// operator works on (BuildPipeTransformationEvaluator), so that no operator's
// constructor writes to the spec of the configuration.
//
// **The spec of the configuration is shared by every build of its operator.**
// A splitter builds the operators of its apply once per partition, each in its
// own goroutine and all from the same TransformationSpec
// (startSplitterChannelHandler), and the constructors write to the spec they
// are given: nine of them force NewRecord (NewGroupByTransformationPipe and
// the operators that build a new record set it true; NewOllamaTransformationPipe,
// NewEmbedTransformationPipe and NewVllmTransformationPipe, which augment the
// input record, set it false), and others fill in their config's defaults
// (applyInferCommonDefaults, the on_error and max_error_count of jetrules and
// render), name the output file (NewPartitionWriterTransformationPipe) or
// prepend the vector mapping (NewEmbedTransformationPipe). Two partitions
// building at once wrote the same fields: a data race, found under -race by
// TestExtCountSplitterCutsEveryPartitionWithTheDomainKey. And a build that is
// not the first read what an earlier one had written: the embed operator's
// second build prepended its vector mapping a second time.
//
// **What a constructor writes is read by the operator it builds and by nothing
// else.** NewRecord is read by the operators that may either build a new
// record or augment the input one (filter, map_record, partition_writer), by
// aggregate's check that it is set, and by the site operators' arguments
// (siteOperatorArgs), all from their own spec, and none of those constructors
// writes it: an operator that forces NewRecord is the only reader of the value
// it forces, so the forced value is held by the copy its pipe keeps. The
// defaults are read by the pipe from its config, which is the copy's.
//
// So each build works on its own copy, made before any constructor runs: the
// TransformationSpec itself, which holds NewRecord and the output channel, and
// every config a constructor writes to, with the output mappings an infer
// operator defaults in place (compileInferMappings). The other configs and
// the column specs are shared as they were, and are only read: a column
// evaluator that rewrites its expression copies it first (NewHashEvaluator).
// A constructor that comes to write to another config must add it here; the
// test that builds every operator of a splitter's partitions twice and checks
// the configuration is left as it was says so
// (TestBuildingAnOperatorLeavesItsSpecAsItWas).
func ownTransformationSpec(spec *TransformationSpec) *TransformationSpec {
	if spec == nil {
		return nil
	}
	own := *spec
	own.AnalyzeConfig = ownConfig(spec.AnalyzeConfig)
	own.AnonymizeConfig = ownConfig(spec.AnonymizeConfig)
	own.JetrulesConfig = ownConfig(spec.JetrulesConfig)
	own.RenderConfig = ownConfig(spec.RenderConfig)
	if own.OllamaConfig = ownConfig(spec.OllamaConfig); own.OllamaConfig != nil {
		own.OllamaConfig.OutputMapping = slices.Clone(spec.OllamaConfig.OutputMapping)
	}
	if own.EmbedConfig = ownConfig(spec.EmbedConfig); own.EmbedConfig != nil {
		own.EmbedConfig.OutputMapping = slices.Clone(spec.EmbedConfig.OutputMapping)
	}
	if own.VllmConfig = ownConfig(spec.VllmConfig); own.VllmConfig != nil {
		own.VllmConfig.OutputMapping = slices.Clone(spec.VllmConfig.OutputMapping)
	}
	return &own
}

// ownConfig returns a copy of the config c points to, or nil when there is none.
func ownConfig[T any](c *T) *T {
	if c == nil {
		return nil
	}
	return new(*c)
}
