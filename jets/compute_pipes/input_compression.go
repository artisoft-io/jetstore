package compute_pipes

import (
	"archive/zip"
	"compress/gzip"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/golang/snappy"
)

// The compressions of a text file: csv, headerless_csv and fixed_width.
//
// A file is **read** in one of inputCompressions:
//
//   - none, which is also what an unset compression means;
//   - snappy, the framing format JetStore writes its stage files in;
//   - gzip (RFC 1952). A file of several gzip members, as concatenating .gz
//     files makes, is read as one stream, as gunzip reads it;
//   - zip, an archive holding exactly one file, which is read as that file. An
//     archive holding more files, or none, is refused, naming the archive and
//     the count (a directory entry is not a file).
//
// A file is **written** in one of outputCompressions only: none or snappy.
//
// A compressed file is read whole, never from a byte range: a range of a
// compressed stream is not a stream, and a zip archive is read from its end. So
// the sharding start assigns each compressed file to one node (splitsFilesOf),
// and a reader handed a byte range of one refuses it, naming the file. Since
// 2026-12-03 gzip and zip join none and snappy; until then a gzip or zip input
// failed in the reader as an unknown compression.
var inputCompressions = []string{"none", "snappy", "gzip", "zip"}

// outputCompressions are the compressions a file is written in (WriteCsvPartition).
var outputCompressions = []string{"none", "snappy"}

// isInputCompression reports whether a text file of compression c can be read.
func isInputCompression(c string) bool {
	return c == "" || slices.Contains(inputCompressions, c)
}

// isOutputCompression reports whether a text file can be written in compression c.
func isOutputCompression(c string) bool {
	return c == "" || slices.Contains(outputCompressions, c)
}

// isCompressed reports whether compression c is one a file is read whole in.
func isCompressed(c string) bool {
	return c != "" && c != "none"
}

// isTextFormat reports whether format is one of the text formats a compression
// applies to. A parquet file carries its own compression, and an xlsx file is
// read as it is stored.
func isTextFormat(format string) bool {
	switch format {
	case "csv", "headerless_csv", "fixed_width":
		return true
	}
	return false
}

// newDecompressingReader returns a reader of the uncompressed content of r, the
// file key of compression, from its beginning, and a function releasing what
// the decompressor holds (it does not close r). key names the file in the
// errors: an unknown compression, a gzip header that does not read, a zip
// archive that does not read or does not hold exactly one file.
func newDecompressingReader(r ReaderAtSeeker, compression, key string) (io.Reader, func() error, error) {
	noop := func() error { return nil }
	switch compression {
	case "none", "":
		return r, noop, nil
	case "snappy":
		return snappy.NewReader(r), noop, nil
	case "gzip":
		gz, err := gzip.NewReader(r)
		if err != nil {
			return nil, noop, fmt.Errorf("error: file '%s' does not read as gzip (compression gzip): %v", key, err)
		}
		return gz, gz.Close, nil
	case "zip":
		member, err := openSingleZipMember(r, key)
		if err != nil {
			return nil, noop, err
		}
		return member, member.Close, nil
	}
	return nil, noop, fmt.Errorf("error: file '%s' has compression '%s', which JetStore does not read: expecting one of %s",
		key, compression, strings.Join(inputCompressions, ", "))
}

// openSingleZipMember opens the one file the zip archive r holds. An archive
// holding none or several is refused, naming the archive, the count and up to
// five of the files.
func openSingleZipMember(r ReaderAtSeeker, key string) (io.ReadCloser, error) {
	size, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, fmt.Errorf("while finding the size of zip archive '%s': %v", key, err)
	}
	if _, err = r.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("while returning to the start of zip archive '%s': %v", key, err)
	}
	archive, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("error: file '%s' does not read as a zip archive (compression zip): %v", key, err)
	}
	var members []*zip.File
	for _, f := range archive.File {
		if !f.FileInfo().IsDir() {
			members = append(members, f)
		}
	}
	if len(members) != 1 {
		names := make([]string, 0, 5)
		for _, f := range members[:min(5, len(members))] {
			names = append(names, f.Name)
		}
		if len(members) > 5 {
			names = append(names, "...")
		}
		return nil, fmt.Errorf("error: zip archive '%s' holds %d files (%s): a zip input must hold exactly one file, "+
			"which is read as the input", key, len(members), strings.Join(names, ", "))
	}
	member, err := members[0].Open()
	if err != nil {
		return nil, fmt.Errorf("while opening '%s' in zip archive '%s': %v", members[0].Name, key, err)
	}
	return member, nil
}

// refuseByteRangeOfCompressedFile is the error a reader returns when handed a
// byte range of a compressed file (filePath.InFileKeyInfo.end > 0), naming the
// file, and nil otherwise. reader names the reader in the message.
func refuseByteRangeOfCompressedFile(filePath *FileName, compression, reader string) error {
	if !isCompressed(compression) || filePath.InFileKeyInfo.end <= 0 {
		return nil
	}
	return fmt.Errorf("error: file '%s' is compressed (%s) and this shard is its bytes %d to %d: "+
		"a compressed file cannot be read from a byte range, only whole (%s)",
		filePath.InFileKeyInfo.key, compression, filePath.InFileKeyInfo.start, filePath.InFileKeyInfo.end, reader)
}

// checkShardingCompression refuses, at the sharding start, an input channel
// whose nodes would read a text format in a compression no reader reads. The
// compression is the one the nodes read with (shardingFileSettingsOf), which
// may come from the source configuration rather than the document.
func checkShardingCompression(channel, format, compression string) error {
	if !isTextFormat(format) || isInputCompression(compression) {
		return nil
	}
	return fmt.Errorf("configuration error: input_channel '%s' reads %s files of compression '%s', which JetStore "+
		"does not read: expecting one of %s", channel, format, compression, strings.Join(inputCompressions, ", "))
}

// validateCompressions refuses a compression a file cannot be read or written
// in, where the document names one:
//
//   - an input channel of type input or stage, or a merge channel, of a text
//     format or of none named (a stage channel's default is headerless_csv),
//     whose compression is not one of inputCompressions;
//   - a schema provider of a text format or of none named, likewise, because
//     the input channels naming it read with its compression;
//   - an output channel of type stage or output, not parquet, whose
//     compression is not one of outputCompressions: gzip and zip are read,
//     never written (WriteCsvPartition refuses them).
//
// A channel of type memory, sql or generator is not checked: the start clears
// its compression, and nothing reads it. Nor is a parquet or xlsx file, which
// carries its own compression or none. It is one of the document checks, so the
// save refuses what the start refuses (configDocumentChecks). Added 2026-12-03,
// with gzip and zip; until then an unknown compression failed every node of the
// step that read it.
func validateCompressions(cpConfig *ComputePipesConfig) error {
	for _, sp := range cpConfig.SchemaProviders {
		if sp == nil || (sp.Format != "" && !isTextFormat(sp.Format)) || isInputCompression(sp.Compression) {
			continue
		}
		return fmt.Errorf("configuration error: schema_provider '%s' has compression '%s', which JetStore does not "+
			"read: expecting one of %s", sp.Key, sp.Compression, strings.Join(inputCompressions, ", "))
	}
	for stepId, step := range allComputePipesSteps(cpConfig) {
		for i := range step {
			channels := []*InputChannelConfig{&step[i].InputChannel}
			for j := range step[i].InputChannel.MergeChannels {
				channels = append(channels, &step[i].InputChannel.MergeChannels[j])
			}
			for j, ic := range channels {
				if j == 0 && ic.Type != "input" && ic.Type != "stage" {
					continue // a memory or generator channel reads no file
				}
				if (ic.Format != "" && !isTextFormat(ic.Format)) || isInputCompression(ic.Compression) {
					continue
				}
				return fmt.Errorf("configuration error: input_channel '%s' (step %d, pipe %d) has compression '%s', "+
					"which JetStore does not read: expecting one of %s",
					ic.Name, stepId, i, ic.Compression, strings.Join(inputCompressions, ", "))
			}
			outputs := []*OutputChannelConfig{}
			for j := range step[i].Apply {
				spec := &step[i].Apply[j]
				outputs = append(outputs, &spec.OutputChannel)
				for _, conditional := range spec.ConditionalConfig {
					if conditional != nil {
						outputs = append(outputs, &conditional.Then.OutputChannel)
					}
				}
			}
			for _, oc := range outputs {
				if (oc.Type != "stage" && oc.Type != "output") || strings.HasPrefix(oc.Format, "parquet") ||
					isOutputCompression(oc.Compression) {
					continue
				}
				return fmt.Errorf("configuration error: output_channel '%s' (step %d, pipe %d) has compression '%s', "+
					"which JetStore does not write: expecting one of %s (gzip and zip are input compressions only)",
					oc.Name, stepId, i, oc.Compression, strings.Join(outputCompressions, ", "))
			}
		}
	}
	return nil
}
