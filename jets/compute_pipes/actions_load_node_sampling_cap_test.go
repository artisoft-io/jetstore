package compute_pipes

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// sampling_max_count caps the node's rows, not each file's: a node reading
// several files keeps at most sampling_max_count rows in all, the first in file
// order, each file sampled from its own first row, whichever the reader. Until 2026-11-29 each read
// stopped at the count for its own file, and the node stopped reading files only
// once its total reached it, so a node could keep up to almost twice the count.

var nodeCapFiles = []struct {
	name  string
	nRows int
}{{"a", 7}, {"b", 13}, {"c", 10}}

// nodeCapWant is what a node keeps of nodeCapFiles: each file's first row then
// every rate-th, in file order, the first maxCount of them (0 for no limit).
func nodeCapWant(rate, maxCount int) [][]any {
	step := max(rate, 1)
	var want [][]any
	for _, f := range nodeCapFiles {
		for i := 0; i < f.nRows; i += step {
			if maxCount > 0 && len(want) >= maxCount {
				return want
			}
			want = append(want, []any{f.name, fmt.Sprintf("%d", i)})
		}
	}
	return want
}

// fixedWidthFileOfRows writes the rows csvFileOfRows writes as fixed-width
// lines: the name in one character, the row number in three.
func fixedWidthFileOfRows(t *testing.T, name string, nRows int) string {
	t.Helper()
	var b strings.Builder
	for i := range nRows {
		fmt.Fprintf(&b, "%s%3d\n", name, i)
	}
	path := filepath.Join(t.TempDir(), name+".txt")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestANodeKeepsAtMostSamplingMaxCountRows(t *testing.T) {
	sp, err := buildFWSchemaProvider([]SchemaColumnSpec{{Name: "name", Length: 1}, {Name: "row", Length: 3}})
	if err != nil {
		t.Fatal(err)
	}
	read := func(format string, rate, maxCount int) ([][]any, error) {
		t.Helper()
		cpCtx := mergeTestContext([]string{"name", "row"})
		ic := &cpCtx.CpConfig.PipesConfig[0].InputChannel
		ic.Name, ic.Format, ic.BadRowsConfig, ic.ReadBatchSize = "input_row", format, nil, 4
		ic.SamplingRate, ic.SamplingMaxCount = rate, maxCount
		if format == "fixed_width" {
			ic.SchemaProvider = "fw"
			cpCtx.SchemaManager = &SchemaManager{schemaProviders: map[string]SchemaProvider{"fw": sp}}
		}
		if format == "xlsx" {
			// A workbook is a main input, read on the sharding step: the xlsx
			// reader sizes its rows from the main input's columns there only.
			cpCtx.CpConfig.CommonRuntimeArgs.CpipesMode = "sharding"
		}
		cpCtx.FileNamesCh = []chan FileName{make(chan FileName, len(nodeCapFiles))}
		for _, f := range nodeCapFiles {
			var path string
			switch format {
			case "csv":
				path = csvFileOfRows(t, f.name, f.nRows)
			case "parquet":
				path = parquetFileOfNamedRows(t, f.name, f.nRows)
			case "xlsx":
				sheet := [][]string{{"name", "row"}}
				for i := range f.nRows {
					sheet = append(sheet, []string{f.name, fmt.Sprintf("%d", i)})
				}
				path = writeTestWorkbook(t, t.TempDir(), []string{"Sheet1"}, [][][]string{sheet})
			default:
				path = fixedWidthFileOfRows(t, f.name, f.nRows)
			}
			cpCtx.FileNamesCh[0] <- FileName{LocalFileName: path, InFileKeyInfo: FileKeyInfo{key: "main/" + f.name}}
		}
		close(cpCtx.FileNamesCh[0])
		ch := make(chan []any, 100)
		if err := cpCtx.loadMainInput(ch, ic, nil); err != nil {
			return nil, err
		}
		var rows [][]any
		for row := range ch {
			name, n := row[0], row[1]
			if format == "fixed_width" {
				n = strings.TrimSpace(n.(string))
			}
			rows = append(rows, []any{name, n})
		}
		close(cpCtx.ChResults.LoadFromS3FilesResultCh)
		for r := range cpCtx.ChResults.LoadFromS3FilesResultCh {
			if r.Err != nil {
				return rows, r.Err
			}
			if r.LoadRowCount != int64(len(rows)) {
				return rows, fmt.Errorf("the node reported %d rows and sent %d", r.LoadRowCount, len(rows))
			}
		}
		return rows, nil
	}

	for _, format := range []string{"csv", "parquet", "fixed_width", "xlsx"} {
		for _, rate := range []int{0, 1, 2, 3, 5} {
			for _, maxCount := range []int{0, 1, 2, 3, 5, 7, 9, 12, 100} {
				want := nodeCapWant(rate, maxCount)
				got, err := read(format, rate, maxCount)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("%s, sampling_rate %d, sampling_max_count %d: the node kept %v (%v), want %v",
						format, rate, maxCount, got, err, want)
				}
			}
		}
	}
}

// A merge channel's sampling_max_count caps the rows the node reads from it, in
// all, across the channel's files.
func TestAMergeChannelKeepsAtMostSamplingMaxCountRows(t *testing.T) {
	for _, maxCount := range []int{0, 1, 5, 9, 100} {
		for _, rate := range []int{0, 2} {
			cpCtx := mergeTestContext([]string{"name", "row"})
			mergeChannel := &InputChannelConfig{Name: "merge_in", Type: "stage",
				FileConfig:   FileConfig{Format: "csv", Delimiter: ',', Compression: "none"},
				SamplingRate: rate, SamplingMaxCount: maxCount}
			fileNamesCh := make(chan FileName, len(nodeCapFiles))
			for _, f := range nodeCapFiles {
				fileNamesCh <- FileName{LocalFileName: csvFileOfRows(t, f.name, f.nRows),
					InFileKeyInfo: FileKeyInfo{key: "stage/" + f.name}}
			}
			close(fileNamesCh)
			ch := make(chan []any, 100)
			err := cpCtx.loadMergeInput(ch, mergeChannel, fileNamesCh)
			var got [][]any
			for row := range ch {
				got = append(got, row)
			}
			want := nodeCapWant(rate, maxCount)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("sampling_rate %d, sampling_max_count %d: the merge channel kept %v (%v), want %v",
					rate, maxCount, got, err, want)
			}
		}
	}
}
