package compute_pipes

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// The main input and a merge channel are read at the same time, each by its own
// goroutine, and each samples on its own count. Until 2026-11-29 the csv,
// fixed-width and xlsx readers counted on one count shared by the node
// (a SamplingCount on ComputePipesContext, since removed), so a main input and a merge channel that
// both set sampling_rate moved each other's count: a data race, and rows kept
// or skipped that the channel's own rate would not have. Run with -race to see
// the race itself; without it the rows read differ often enough to fail.
func TestTheMainInputAndAMergeChannelSampleOnTheirOwnCounts(t *testing.T) {
	const nRows = 20000
	main := csvFileOfRows(t, "main", nRows)
	merge := csvFileOfRows(t, "merge", nRows)
	newCtx := func() (*ComputePipesContext, *InputChannelConfig) {
		cpCtx := mergeTestContext([]string{"name", "row"})
		cpCtx.CpConfig.PipesConfig[0].InputChannel.SamplingRate = 3
		return cpCtx, &InputChannelConfig{Name: "merge_in", Type: "stage", SamplingRate: 2,
			FileConfig: FileConfig{Format: "csv", Delimiter: ',', Compression: "none"}}
	}
	// What each reads alone: its first row, then every rate-th row.
	wantMain, wantMerge := sampledRows("main", nRows, 3), sampledRows("merge", nRows, 2)

	for i := range 5 {
		cpCtx, mergeChannel := newCtx()
		var gotMain, gotMerge [][]any
		var mainErr, mergeErr error
		var wg sync.WaitGroup
		wg.Go(func() {
			fh, err := os.Open(main)
			if err != nil {
				mainErr = err
				return
			}
			defer fh.Close()
			ch := make(chan []any, 5)
			var drained sync.WaitGroup
			drained.Go(func() {
				for row := range ch {
					gotMain = append(gotMain, row)
				}
			})
			_, _, mainErr = cpCtx.ReadCsvFile(&FileName{LocalFileName: main,
				InFileKeyInfo: FileKeyInfo{key: "main/part0001"}}, fh, nil, nil, ch, nil)
			close(ch)
			drained.Wait()
		})
		wg.Go(func() {
			// loadMergeInput removes the file it read: give it a copy
			copyPath := filepath.Join(t.TempDir(), "merge_copy")
			b, err := os.ReadFile(merge)
			if err == nil {
				err = os.WriteFile(copyPath, b, 0o644)
			}
			if err != nil {
				mergeErr = err
				return
			}
			fileNamesCh := make(chan FileName, 1)
			fileNamesCh <- FileName{LocalFileName: copyPath, InFileKeyInfo: FileKeyInfo{key: "stage/part0001"}}
			close(fileNamesCh)
			ch := make(chan []any, 5)
			var drained sync.WaitGroup
			drained.Go(func() {
				for row := range ch {
					gotMerge = append(gotMerge, row)
				}
			})
			mergeErr = cpCtx.loadMergeInput(ch, mergeChannel, fileNamesCh)
			drained.Wait()
		})
		wg.Wait()
		if mainErr != nil || mergeErr != nil {
			t.Fatalf("run %d: main input: %v, merge channel: %v", i, mainErr, mergeErr)
		}
		if !reflect.DeepEqual(gotMain, wantMain) {
			t.Errorf("run %d: the main input, sampling every 3rd row, read %d rows, want %d", i, len(gotMain), len(wantMain))
		}
		if !reflect.DeepEqual(gotMerge, wantMerge) {
			t.Errorf("run %d: the merge channel, sampling every 2nd row, read %d rows, want %d", i, len(gotMerge), len(wantMerge))
		}
		if t.Failed() {
			return
		}
	}
}

// A merge channel's file that cannot be read is reported to the node once, with
// the rows read before it. Until 2026-11-29 a file that failed to open, or a
// format the merge channel cannot read, was reported twice: once where it failed
// and again when the loader returned. The node sums every report, so it counted
// the channel's rows twice and listed the error twice.
func TestAMergeChannelFailureIsReportedOnce(t *testing.T) {
	for _, c := range []struct {
		name   string
		format string
		files  []string
		want   int64
	}{
		{"a file that does not open", "csv", []string{"good", "missing"}, 2},
		{"a format the merge channel cannot read", "fixed_width", []string{"good"}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			cpCtx := mergeTestContext([]string{"name", "row"})
			mergeChannel := &InputChannelConfig{Name: "merge_in", Type: "stage",
				FileConfig: FileConfig{Format: c.format, Delimiter: ',', Compression: "none"}}
			fileNamesCh := make(chan FileName, len(c.files))
			for _, f := range c.files {
				path := filepath.Join(t.TempDir(), f)
				if f == "good" {
					path = csvFileOfRows(t, "merge", 2)
				}
				fileNamesCh <- FileName{LocalFileName: path, InFileKeyInfo: FileKeyInfo{key: "stage/" + f}}
			}
			close(fileNamesCh)
			ch := make(chan []any, 50)
			if err := cpCtx.loadMergeInput(ch, mergeChannel, fileNamesCh); err == nil {
				t.Errorf("loadMergeInput returned no error")
			}
			assertOneFailureReport(t, cpCtx, c.want)
		})
	}
}

// The main input is reported to the node in the same way.
func TestAMainInputFailureIsReportedOnce(t *testing.T) {
	for _, c := range []struct {
		name   string
		format string
		files  []string
		want   int64
	}{
		{"a file that does not open", "csv", []string{"good", "missing"}, 2},
		{"a format no reader reads", "unknown", []string{"good"}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			cpCtx := mergeTestContext([]string{"name", "row"})
			ic := &cpCtx.CpConfig.PipesConfig[0].InputChannel
			ic.Name, ic.Format, ic.BadRowsConfig = "input_row", c.format, nil
			cpCtx.FileNamesCh = []chan FileName{make(chan FileName, len(c.files))}
			for _, f := range c.files {
				path := filepath.Join(t.TempDir(), f)
				if f == "good" {
					path = csvFileOfRows(t, "main", 2)
				}
				cpCtx.FileNamesCh[0] <- FileName{LocalFileName: path, InFileKeyInfo: FileKeyInfo{key: "main/" + f}}
			}
			close(cpCtx.FileNamesCh[0])
			ch := make(chan []any, 50)
			if err := cpCtx.loadMainInput(ch, ic, nil); err == nil {
				t.Errorf("loadMainInput returned no error")
			}
			assertOneFailureReport(t, cpCtx, c.want)
		})
	}
}

// A shard of a parquet file is a share of its rows, so the main input's parquet
// files are downloaded whole. A merge channel reads csv or headerless_csv only,
// and its files are downloaded as any csv file is, whatever the main input
// channel's format: until 2026-11-29 they were downloaded on the main input's.
func TestOnlyTheMainInputIsDownloadedWholeWhenParquet(t *testing.T) {
	for _, c := range []struct {
		mainFormat          string
		wantMain, wantMerge bool
	}{
		{"parquet", true, false},
		{"parquet_select", true, false},
		{"csv", false, false},
		{"headerless_csv", false, false},
	} {
		cpCtx := ComputePipesContextTestBuilder{Format: c.mainFormat, CpipesMode: "reducing"}.build()
		if got := cpCtx.downloadsWhole(true); got != c.wantMain {
			t.Errorf("main input %s: downloaded whole %v, want %v", c.mainFormat, got, c.wantMain)
		}
		if got := cpCtx.downloadsWhole(false); got != c.wantMerge {
			t.Errorf("a merge channel beside a %s main input: downloaded whole %v, want %v", c.mainFormat, got, c.wantMerge)
		}
	}
}

// assertOneFailureReport checks the loader reported to the node exactly one
// result, with an error and wantRows rows.
func assertOneFailureReport(t *testing.T, cpCtx *ComputePipesContext, wantRows int64) {
	t.Helper()
	close(cpCtx.ChResults.LoadFromS3FilesResultCh)
	var reports []LoadFromS3FilesResult
	for r := range cpCtx.ChResults.LoadFromS3FilesResultCh {
		reports = append(reports, r)
	}
	if len(reports) != 1 {
		t.Fatalf("the loader reported %d results, want 1: %+v", len(reports), reports)
	}
	if reports[0].Err == nil {
		t.Errorf("the loader reported no error: %+v", reports[0])
	}
	if reports[0].LoadRowCount != wantRows {
		t.Errorf("the loader reported %d rows read, want %d", reports[0].LoadRowCount, wantRows)
	}
}

// csvFileOfRows writes a csv file with a header line and nRows rows, the i-th
// being name,i, and returns its path.
func csvFileOfRows(t *testing.T, name string, nRows int) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("name,row\n")
	for i := range nRows {
		fmt.Fprintf(&b, "%s,%d\n", name, i)
	}
	path := filepath.Join(t.TempDir(), name+".csv")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// sampledRows is what a csv reader sampling at rate keeps of csvFileOfRows'
// rows: the first, then every rate-th.
func sampledRows(name string, nRows, rate int) [][]any {
	var rows [][]any
	for i := 0; i < nRows; i += rate {
		rows = append(rows, []any{name, fmt.Sprintf("%d", i)})
	}
	return rows
}
