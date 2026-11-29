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

	// Read alone, a file of 10 rows sampled at 3 keeps its rows 2, 5 and 8.
	var want [][]any
	for i := rate - 1; i < nRows; i += rate {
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
