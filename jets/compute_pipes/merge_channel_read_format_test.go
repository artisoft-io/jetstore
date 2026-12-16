package compute_pipes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A merge channel's stage written as parquet, where the start could not see
// it: its format came only from a schema provider supplied at run time, or the
// stage was written by another run (file_key, read_session_id). The merge read
// refuses the file before it parses a row of it, naming the channel and the
// formats. Until 2026-12-13 the csv reader read the parquet bytes: with the
// stage default, snappy, it failed with "snappy: corrupt input"; uncompressed,
// it sent a row of binary before failing on the field count.
func TestAMergeChannelRefusesAParquetFileBeforeReadingARow(t *testing.T) {
	parquetBytes, err := os.ReadFile(decimalParquetFile(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, compression := range []string{"snappy", "none"} {
		t.Run(compression, func(t *testing.T) {
			cpCtx := mergeTestContext([]string{"name", "row"})
			mergeChannel := &InputChannelConfig{Name: "merge_in", Type: "stage", ReadStepId: "s1",
				FileConfig: FileConfig{Format: "headerless_csv", Compression: compression, Delimiter: ','}}
			rows, err := readMergeChannel(t, cpCtx, mergeChannel, parquetBytes)
			if err == nil {
				t.Fatalf("the parquet file was read, rows %v", rows)
			}
			for _, s := range []string{"'merge_in'", "stage/part0001", "parquet", "headerless_csv"} {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("the refusal %q does not say %s", err, s)
				}
			}
			if len(rows) > 0 {
				t.Errorf("rows were sent before the refusal: %d", len(rows))
			}
		})
	}
	// A csv stage is read as before, compressed or not
	cpCtx := mergeTestContext([]string{"name", "row"})
	rows, err := readMergeChannel(t, cpCtx, &InputChannelConfig{Name: "merge_in", Type: "stage",
		FileConfig: FileConfig{Format: "headerless_csv", Compression: "snappy", Delimiter: ','}},
		snappyBytes(t, "PAR1,x\nb,y\n"))
	if err != nil || len(rows) != 2 {
		t.Errorf("a csv stage: rows %v, error %v; want its 2 rows", rows, err)
	}
	cpCtx = mergeTestContext([]string{"name", "row"})
	rows, err = readMergeChannel(t, cpCtx, &InputChannelConfig{Name: "merge_in", Type: "stage",
		FileConfig: FileConfig{Format: "headerless_csv", Compression: "none", Delimiter: ','}},
		[]byte("PAR1,x\nb,PAR1"))
	if err != nil || len(rows) != 2 {
		t.Errorf("an uncompressed csv stage starting and ending with PAR1: rows %v, error %v; want its 2 rows", rows, err)
	}
}

// A merge channel whose format, resolved at run time, is not csv or
// headerless_csv is refused at the read's start, before any of its files is
// read, naming the channel and the format. Until 2026-12-13 it was refused at
// its first file, once that file had been listed, downloaded and opened.
func TestAMergeChannelInAFormatItCannotReadIsRefusedBeforeItsFiles(t *testing.T) {
	cpCtx := mergeTestContext([]string{"name", "row"})
	mergeChannel := &InputChannelConfig{Name: "merge_in", Type: "stage",
		FileConfig: FileConfig{Format: "parquet", Delimiter: ','}}
	fileNamesCh := make(chan FileName, 1)
	// A file that is not there: the read must not get as far as opening it
	fileNamesCh <- FileName{LocalFileName: filepath.Join(t.TempDir(), "absent"),
		InFileKeyInfo: FileKeyInfo{key: "stage/part0001"}}
	close(fileNamesCh)
	ch := make(chan []any, 5)
	err := cpCtx.loadMergeInput(ch, mergeChannel, fileNamesCh)
	if err == nil {
		t.Fatal("the merge channel was not refused")
	}
	for _, s := range []string{"'merge_in'", "'parquet'", "csv or headerless_csv"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("the refusal %q does not say %s", err, s)
		}
	}
	assertOneFailureReport(t, cpCtx, 0)
}
