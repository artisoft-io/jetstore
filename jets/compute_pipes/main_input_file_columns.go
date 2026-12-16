package compute_pipes

import (
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/artisoft-io/jetstore/jets/schema"
)

// The columns of a main input of several files, checked file by file. Added
// 2026-12-14.
//
// A csv or xlsx main input with no columns declared takes its columns from the
// header of the run's first file, which the sharding start reads
// (takeFileHeader), and every file is then read at the positions of that
// header. Until 2026-12-14 the header of every other file was skipped unread,
// so a file whose columns were in another order was read with each value under
// another column's name, and nothing said so. The start now hands the first
// file's header to the nodes (InputSourceSpec.FileHeader), and each node
// compares the header of every other file with it as it skips it
// (checkMainInputFileHeader):
//
//   - a column of one header found at another position in the other (columns
//     moved, inserted or removed before the end) fails the read, naming the
//     file, the position and both names: the file's values would be read
//     under other columns' names;
//   - a column renamed in place, or columns added or missing at the end, is
//     logged and read as before: positions still hold the same columns, and
//     the read pads a short row and keeps or drops (drop_excedent_headers) a
//     long one as it always has.
//
// The first file itself is not compared with its own header, which the start
// and the node read with their own csv settings.
//
// A main input with declared columns (input_columns_json, the schema
// provider's columns, a fixed_width layout) is not checked: its columns are the
// configuration's, not a file's, and a headerless format has no header.
//
// A parquet main input with no columns declared takes its columns from each
// node's first file's schema (resolveParquetMainInput) and reads every column
// by name, so a column missing from a later file fails its read, naming it.
// Until 2026-12-14 a later file with a column the first did not have was read
// without it, and a node whose first file had it gave its records a column the
// other nodes' records did not. Each node now refuses a file whose columns are
// not its first file's (checkParquetFileColumns), naming the columns that
// differ.
//
// Since 2026-12-14 too, the nodes share the run's first file's columns: the
// sharding start reads them from that file's footer (parquet_first_file_columns.go)
// and hands them to the nodes as it hands a csv header (InputSourceSpec.FileHeader).
// Each node takes them, in their order, as the main input's columns, and refuses
// any file without them, its own first file included. Until then each node took
// its own first file's columns, so two nodes whose files differed wholly, or
// held the same columns in another order, each read its own columns, and node
// 0's were the ones recorded for the later steps. Declaring the columns gives
// every node the same columns, as before.

// checkFileHeader checks the header of a file of a sharding step's main input
// against the run's first file's, when that header gave the run its columns:
// not the first file itself, and not a merge channel's file (mainInput false).
func (cpCtx *ComputePipesContext) checkFileHeader(filePath *FileName, mainInput bool, header []string) error {
	args := cpCtx.CpConfig.CommonRuntimeArgs
	if !mainInput || args == nil || args.CpipesMode != "sharding" || args.SourcesConfig.MainInput == nil {
		return nil
	}
	mi := args.SourcesConfig.MainInput
	if len(mi.FileHeader) == 0 || filePath.InFileKeyInfo.key == mi.FileHeaderKey {
		return nil
	}
	return checkMainInputFileHeader(filePath.InFileKeyInfo.key, header, mi.FileHeaderKey, mi.FileHeader)
}

// checkMainInputFileHeader compares the header of a main input file, key, with
// the header of the run's first file, firstKey, as described above. The two
// are compared as the start reads a header: a byte order mark dropped from the
// first name, an empty name read as FILLER.
func checkMainInputFileHeader(key string, header []string, firstKey string, first []string) error {
	h := normaliseFileHeader(header)
	f := normaliseFileHeader(first)
	if slices.Equal(h, f) {
		return nil
	}
	n := min(len(h), len(f))
	var renamed []string
	for i := range n {
		if h[i] == f[i] {
			continue
		}
		if j := slices.Index(f, h[i]); j >= 0 {
			return fmt.Errorf("error: main input file '%s' has its columns in another order than the run's first file "+
				"'%s', whose header gives the run its columns: column %d is '%s' in the file and '%s' in the first file, "+
				"which has '%s' at column %d; the file's values would be read under other columns' names",
				key, firstKey, i+1, h[i], f[i], h[i], j+1)
		}
		if j := slices.Index(h, f[i]); j >= 0 {
			return fmt.Errorf("error: main input file '%s' has its columns in another order than the run's first file "+
				"'%s', whose header gives the run its columns: column %d is '%s' in the file and '%s' in the first file, "+
				"which the file has at column %d; the file's values would be read under other columns' names",
				key, firstKey, i+1, h[i], f[i], j+1)
		}
		renamed = append(renamed, fmt.Sprintf("%d '%s' (first file '%s')", i+1, h[i], f[i]))
	}
	if len(renamed) > 0 {
		log.Printf("Main input file %s: its header names columns other than the first file %s's at the same "+
			"positions, read as the first file's: %s", key, firstKey, strings.Join(renamed, ", "))
	}
	if len(h) != len(f) {
		log.Printf("Main input file %s has %d columns and the first file %s has %d; the first %d are read as "+
			"the first file's", key, len(h), firstKey, len(f), n)
	}
	return nil
}

// normaliseFileHeader returns the header as the sharding start takes it from a
// file: without a byte order mark before its first name, and an empty name read
// as FILLER (AdjustFillers).
func normaliseFileHeader(header []string) []string {
	out := slices.Clone(header)
	if len(out) > 0 {
		out[0] = strings.TrimPrefix(out[0], "\ufeff")
	}
	_ = AdjustFillers(false, &out)
	return out
}

// parquetFirstFile is the run's first parquet file of the main input and its
// columns, or the node's first when the start gave none, when the main input
// declares no columns (resolveParquetMainInput).
// mainInputFirstFile is the header of the run's first csv or xlsx file, which
// the sharding start read (takeFileHeader), and its key.
type mainInputFirstFile struct {
	header []string
	key    string
}

type parquetFirstFile struct {
	key     string
	columns []string
}

// checkParquetFileColumns refuses a parquet file of the main input, key, whose
// columns are not those of the run's first file, first, in any order, as
// described above.
func checkParquetFileColumns(key string, columns []string, first *parquetFirstFile) error {
	if first == nil || key == first.key {
		return nil
	}
	extra := missingFrom(columns, first.columns)
	missing := missingFrom(first.columns, columns)
	if len(extra) == 0 && len(missing) == 0 {
		return nil
	}
	var diff []string
	if len(extra) > 0 {
		diff = append(diff, fmt.Sprintf("it has %s, which the first file does not", quoteNames(extra)))
	}
	if len(missing) > 0 {
		diff = append(diff, fmt.Sprintf("it does not have %s, which the first file has", quoteNames(missing)))
	}
	return fmt.Errorf("error: main input parquet file '%s' has other columns than the main input's first file '%s', "+
		"whose schema gives the main input its columns when none are declared: %s. Declare the main input's "+
		"columns (input_columns, input_columns_json or the schema provider's columns) to read the columns the "+
		"files have in common", key, first.key, strings.Join(diff, "; "))
}

// missingFrom is the names of a that b does not have, in a's order.
func missingFrom(a, b []string) []string {
	var out []string
	for _, n := range a {
		if !slices.Contains(b, n) {
			out = append(out, n)
		}
	}
	return out
}

func quoteNames(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = "'" + n + "'"
	}
	return strings.Join(q, ", ")
}

// takeUniquefiedColumns keeps the original names of the main input's columns
// when making them unique renamed one (a second a is a_2), so that a step with
// use_original_headers writes a again. A parquet main input's columns are
// declared when the start has any, and are refused if they name a column more
// than once: node 0 resolves the parquet columns again, finds them already
// unique, and records them without their original names, so a later step would
// write a_2. A header read from a file, and a format other than parquet, keep
// their repeated names.
func (cpss *CpipesStartup) takeUniquefiedColumns(format string, unique *schema.HeadersUniquefied) error {
	if !unique.Modified {
		return nil
	}
	if strings.HasPrefix(format, "parquet") {
		var repeated []string
		seen := make(map[string]bool)
		for _, name := range unique.OriginalHeaders {
			if seen[name] && !slices.Contains(repeated, name) {
				repeated = append(repeated, name)
			}
			seen[name] = true
		}
		return fmt.Errorf("error: the parquet main input's declared columns name %s more than once (the source "+
			"configuration's input columns, or the schema provider's headers or columns): declare each column once",
			quoteNames(repeated))
	}
	cpss.InputColumnsOriginal = unique.OriginalHeaders
	log.Printf("*** Uniquefied Input Columns: %v\n", unique.UniqueHeaders)
	return nil
}
