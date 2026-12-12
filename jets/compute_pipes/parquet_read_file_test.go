package compute_pipes

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/apache/arrow/go/v17/arrow"
	"github.com/apache/arrow/go/v17/arrow/array"
	"github.com/apache/arrow/go/v17/arrow/memory"
	"github.com/apache/arrow/go/v17/parquet/pqarrow"
)

// A parquet main input samples each file from its first row, as the csv,
// fixed-width and xlsx readers do. Until 2026-11-29 the parquet reader kept its
// count on the node's context and carried it from one file to the next, so the
// rows a sample kept of a file depended on how many rows the files read before
// it held.
func TestAParquetSampleRestartsAtEachFile(t *testing.T) {
	const nRows, rate = 10, 3
	cpCtx := ComputePipesContextTestBuilder{
		CpipesMode:   "reducing",
		Format:       "parquet",
		InputColumns: []string{"name", "row"},
		SamplingRate: rate,
	}.build()

	// Read alone, a file of 10 rows sampled at 3 keeps its rows 0, 3, 6 and 9,
	// as the csv reader does (TestAParquetSampleKeepsTheRowsOfACsvSample).
	var want [][]any
	for i := 0; i < nRows; i += rate {
		want = append(want, []any{"part", fmt.Sprintf("%d", i)})
	}
	for _, part := range []string{"part0001", "part0002", "part0003"} {
		path := parquetFileOfRows(t, part, nRows)
		got := readParquetFile(t, cpCtx, path)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: sampled rows %v, want %v", part, got, want)
		}
	}
}

// A parquet sample keeps the rows a csv sample of the same rows keeps: the
// first row, then every sampling_rate-th, up to sampling_max_count rows. Until
// 2026-11-29 the parquet reader skipped the first row and kept rows rate-1,
// 2*rate-1 and so on. The files are read in batches of 4 rows, so a sample
// crosses batches.
func TestAParquetSampleKeepsTheRowsOfACsvSample(t *testing.T) {
	const nRows = 23
	rowsOf := func(rows [][]any) []any {
		var r []any
		for _, row := range rows {
			r = append(r, row[1])
		}
		return r
	}
	csvPath := csvFileOfRows(t, "part", nRows)
	parquetPath := parquetFileOfRows(t, "part0001", nRows)
	for _, rate := range []int{0, 1, 2, 3, 5} {
		for _, maxCount := range []int{0, 3} {
			csvCtx := mergeTestContext([]string{"name", "row"})
			csvCtx.CpConfig.PipesConfig[0].InputChannel.SamplingRate = rate
			csvCtx.CpConfig.PipesConfig[0].InputChannel.SamplingMaxCount = maxCount
			fh, err := os.Open(csvPath)
			if err != nil {
				t.Fatal(err)
			}
			ch := make(chan []any, nRows+1)
			_, _, err = csvCtx.ReadCsvFile(&FileName{LocalFileName: csvPath,
				InFileKeyInfo: FileKeyInfo{key: "main/part0001"}}, fh, nil, nil, ch, nil)
			fh.Close()
			if err != nil {
				t.Fatal(err)
			}
			close(ch)
			var csvRows [][]any
			for row := range ch {
				csvRows = append(csvRows, row)
			}

			parquetCtx := ComputePipesContextTestBuilder{
				CpipesMode:       "reducing",
				Format:           "parquet",
				InputColumns:     []string{"name", "row"},
				SamplingRate:     rate,
				SamplingMaxCount: maxCount,
			}.build()
			got, want := rowsOf(readParquetFile(t, parquetCtx, parquetPath)), rowsOf(csvRows)
			if len(want) == 0 || !reflect.DeepEqual(got, want) {
				t.Errorf("sampling_rate %d, sampling_max_count %d: parquet kept rows %v, csv %v", rate, maxCount, got, want)
			}
		}
	}
}

// readParquetFile has the parquet reader read the file at path as the main
// input and returns the rows it sent.
func readParquetFile(t *testing.T, cpCtx *ComputePipesContext, path string) [][]any {
	t.Helper()
	fh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	ch := make(chan []any, 100)
	if _, err := cpCtx.ReadParquetFileV2(&FileName{LocalFileName: path,
		InFileKeyInfo: FileKeyInfo{key: "main/" + filepath.Base(path)}}, fh, 4, nil, nil, nil, ch); err != nil {
		t.Fatal(err)
	}
	close(ch)
	var got [][]any
	for row := range ch {
		got = append(got, row)
	}
	return got
}

// parquetFileOfRows writes a parquet file of two string columns, name and row,
// and nRows rows, the i-th being "part",i, and returns its path.
func parquetFileOfRows(t *testing.T, name string, nRows int) string {
	t.Helper()
	pool := memory.NewGoAllocator()
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "name", Type: arrow.BinaryTypes.String},
		{Name: "row", Type: arrow.BinaryTypes.String},
	}, nil)
	b := array.NewRecordBuilder(pool, schema)
	defer b.Release()
	for i := range nRows {
		b.Field(0).(*array.StringBuilder).Append("part")
		b.Field(1).(*array.StringBuilder).Append(fmt.Sprintf("%d", i))
	}
	record := b.NewRecord()
	defer record.Release()
	table := array.NewTableFromRecords(schema, []arrow.Record{record})
	defer table.Release()

	path := filepath.Join(t.TempDir(), name+".parquet")
	fout, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fout.Close()
	if err := pqarrow.WriteTable(table, fout, 4, nil, pqarrow.DefaultWriterProps()); err != nil {
		t.Fatal(err)
	}
	return path
}

// A parquet read stops once its sample holds sampling_max_count rows, as the csv
// reader stops: the batch that reaches the count reports the read done, and no
// later batch is read. Until 2026-11-29 it reported the read not done, so every
// later batch of the file was read and each of its rows dropped.
func TestAParquetSampleStopsAtItsMaxCount(t *testing.T) {
	for _, c := range []struct {
		rate, maxCount int64
		wantRows       int64
		wantDone       bool
	}{
		{0, 2, 2, true},
		{2, 2, 2, true}, // rows 0 and 2 kept, the read stops at row 4
		{0, 0, 6, false},
		{0, 6, 6, false}, // the count is reached by the batch's last row: the next batch says done
	} {
		cpCtx := ComputePipesContextTestBuilder{
			CpipesMode:   "reducing",
			Format:       "parquet",
			InputColumns: []string{"name", "row"},
		}.build()
		pool := memory.NewGoAllocator()
		schema := arrow.NewSchema([]arrow.Field{
			{Name: "name", Type: arrow.BinaryTypes.String},
			{Name: "row", Type: arrow.BinaryTypes.String},
		}, nil)
		b := array.NewRecordBuilder(pool, schema)
		for i := range 6 {
			b.Field(0).(*array.StringBuilder).Append("part")
			b.Field(1).(*array.StringBuilder).Append(fmt.Sprintf("%d", i))
		}
		record := b.NewRecord()
		b.Release()
		ch := make(chan []any, 10)
		var samplingCount int64
		_, rows, done, err := cpCtx.processRecord(ch, record, NewParquetSchemaInfo(schema).Fields, 2, nil, 0, false, nil,
			0, 0, c.rate, c.maxCount, &samplingCount, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if rows != c.wantRows || done != c.wantDone {
			t.Errorf("sampling_rate %d, sampling_max_count %d: sent %d rows, done %v; want %d, done %v",
				c.rate, c.maxCount, rows, done, c.wantRows, c.wantDone)
		}
	}
}
