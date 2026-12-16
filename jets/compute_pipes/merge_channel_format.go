package compute_pipes

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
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
// 2026-12-13, by validateMergeChannelFormats; what the document does not show
// (a format a schema provider supplies only at run time, a stage written by
// another run) is refused by the merge read, before a row of the file is
// parsed (loadMergeInput, refuseParquetMergeFile).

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

// parquetMagic opens and closes every parquet file.
var parquetMagic = []byte("PAR1")

// refuseParquetMergeFile refuses a merge channel's file that is a parquet file,
// before any of it is parsed, naming the channel, the file and the format the
// channel reads it in. The start refuses a merge channel reading a stage that
// the document writes as parquet (validateMergeChannelFormats); a stage whose
// parquet format comes only from a schema provider supplied at run time, or
// one written by another run (file_key, read_session_id), reaches the read.
// Until 2026-12-13 the csv reader then read its bytes: with the stage default,
// snappy, it failed with "snappy: corrupt input"; uncompressed, it sent a row of
// binary before failing.
//
// A file is taken as parquet when it opens and closes with the parquet magic
// bytes and the footer length before the closing magic fits the file, so a csv
// file whose first value starts with PAR1 is not refused. A compressed csv file
// opens with its compression's header, never the parquet magic.
func refuseParquetMergeFile(f *os.File, file *FileName, mc *InputChannelConfig) error {
	if !isParquetFile(f) {
		return nil
	}
	return fmt.Errorf("error: merge channel '%s' reads '%s', a parquet file, as %s (compression '%s'): a merge "+
		"channel is read as %s only, and the stage it reads was written as parquet (its format perhaps given at "+
		"run time by a schema provider, or written by another run); write that stage as headerless_csv (the stage "+
		"default), or read it as the step's input_channel", mc.Name, file.InFileKeyInfo.key, mc.Format,
		mc.Compression, strings.Join(mergeChannelFormats, " or "))
}

// isParquetFile reports whether f, read whole, is a parquet file: its first and
// last four bytes are the parquet magic, and the footer length written before
// the last four fits in the file. It reads with ReadAt, so the file's position
// is left where it is.
func isParquetFile(f *os.File) bool {
	info, err := f.Stat()
	if err != nil || info.Size() < 12 {
		return false
	}
	size := info.Size()
	head := make([]byte, 4)
	tail := make([]byte, 8)
	if _, err := f.ReadAt(head, 0); err != nil {
		return false
	}
	if _, err := f.ReadAt(tail, size-8); err != nil {
		return false
	}
	if !bytes.Equal(head, parquetMagic) || !bytes.Equal(tail[4:], parquetMagic) {
		return false
	}
	footerLength := int64(binary.LittleEndian.Uint32(tail[:4]))
	return footerLength > 0 && footerLength <= size-12
}
