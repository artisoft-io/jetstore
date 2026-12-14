package compute_pipes

import (
	"fmt"
	"strings"
)

// What a merge channel can read. A node reads a merge channel's files with the
// csv reader only (loadMergeInput): a merge channel reads a stage, and a stage
// is written as headerless_csv unless its output channel says otherwise. A
// stage output channel may be written as parquet (OutputChannelConfig.Format,
// validateOutputChConfig), and nothing stopped a merge channel from reading one:
// with a parquet format the node failed on the first file ("unsupported file
// format"), and with the default format it read the parquet bytes as snappy
// compressed csv and failed ("snappy: corrupt input"), or, uncompressed, sent
// a row of binary before failing. Refused at the start and on save since
// 2026-12-13, by validateMergeChannelFormats.

// mergeChannelFormats are the formats a node reads a merge channel's files in.
var mergeChannelFormats = []string{"csv", "headerless_csv"}

// validateMergeChannelFormats refuses a merge channel (on pipe 0 of a step, the
// only one read, validateMergeChannelPlacement) that the node cannot read:
//
//   - one whose format, its own or its schema provider's, is not csv or
//     headerless_csv (the default, applyMergeChannelDefaults);
//   - one reading this session's stage by read_step_id (no file_key, no
//     read_session_id) when an output channel of the document writes that step
//     as parquet. A stage read through file_key or from another session is
//     written by another run, which the document does not show.
//
// It reads the document only, so the start and the .pc.json save refuse the same
// documents (configDocumentChecks); at the start, a schema provider's format may
// have been supplied by the run (the main input's, from its source
// configuration), and is then read as supplied.
func validateMergeChannelFormats(cpConfig *ComputePipesConfig) error {
	parquetStages := parquetStageWriters(cpConfig)
	for _, step := range documentSteps(cpConfig) {
		if len(step.pipes) == 0 {
			continue
		}
		ic := &step.pipes[0].InputChannel
		for i := range ic.MergeChannels {
			mc := &ic.MergeChannels[i]
			format := mc.Format
			if format == "" && mc.SchemaProvider != "" {
				if sp := cpConfig.GetSchemaProviderSpec(mc.SchemaProvider); sp != nil {
					format = sp.Format
				}
			}
			if format != "" && !isMergeChannelFormat(format) {
				return fmt.Errorf("configuration error: %s, merge channel '%s' of input_channel '%s' has format '%s': "+
					"a merge channel is read as %s only (a stage is written as headerless_csv by default); write the "+
					"stage it reads in one of them, or read it as the step's input_channel", step.name, mc.Name, ic.Name,
					format, strings.Join(mergeChannelFormats, " or "))
			}
			if mc.FileKey != "" || mc.ReadSessionId != "" || mc.ReadStepId == "" {
				continue
			}
			if writer, ok := parquetStages[mc.ReadStepId]; ok {
				return fmt.Errorf("configuration error: %s, merge channel '%s' of input_channel '%s' reads step '%s', "+
					"which output channel '%s' writes as parquet: a merge channel is read as %s only; write that "+
					"stage as headerless_csv (the stage default), or read it as the step's input_channel",
					step.name, mc.Name, ic.Name, mc.ReadStepId, writer, strings.Join(mergeChannelFormats, " or "))
			}
		}
	}
	return nil
}

// isMergeChannelFormat reports whether a node reads a merge channel's files in
// the format.
func isMergeChannelFormat(format string) bool {
	for _, f := range mergeChannelFormats {
		if format == f {
			return true
		}
	}
	return false
}

// parquetStageWriters returns, by write_step_id, the name of an output channel
// of type stage that writes that step as parquet: its format, or its schema
// provider's, is a parquet format, or it is a partition_writer's with a
// parquet_writer. A conditional_config override's output channel is included.
func parquetStageWriters(cpConfig *ComputePipesConfig) map[string]string {
	writers := make(map[string]string)
	add := func(spec *TransformationSpec) {
		oc := &spec.OutputChannel
		if oc.Type != "stage" || oc.WriteStepId == "" {
			return
		}
		format := oc.Format
		if format == "" && oc.SchemaProvider != "" {
			if sp := cpConfig.GetSchemaProviderSpec(oc.SchemaProvider); sp != nil {
				format = sp.Format
			}
		}
		parquetWriter := spec.Type == "partition_writer" && spec.PartitionWriterConfig != nil &&
			spec.PartitionWriterConfig.DeviceWriterType == "parquet_writer"
		if strings.HasPrefix(format, "parquet") || parquetWriter {
			if _, ok := writers[oc.WriteStepId]; !ok {
				writers[oc.WriteStepId] = oc.Name
			}
		}
	}
	for _, step := range documentSteps(cpConfig) {
		for i := range step.pipes {
			for j := range step.pipes[i].Apply {
				spec := &step.pipes[i].Apply[j]
				add(spec)
				for _, conditional := range spec.ConditionalConfig {
					if conditional != nil {
						add(&conditional.Then)
					}
				}
			}
		}
	}
	return writers
}
