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

// The csv and parquet readers keep the same sample of the same rows, read as a
// node reads its main input (loadMainInput): several files, each sampled from its
// own first row and then every sampling_rate-th row, the node keeping at most
// sampling_max_count rows in all: each read stops once the node's rows reach the
// count, and no file is read after. The two readers count differently (the parquet reader
// carries its count from batch to batch of a file, here batches of 4 rows), and
// keep the same rows. Checked 2026-11-29.
func TestTheCsvAndParquetReadersKeepTheSameSample(t *testing.T) {
	files := []struct {
		name  string
		nRows int
	}{{"a", 7}, {"b", 13}, {"c", 10}}

	read := func(format string, rate, maxCount int) [][]any {
		t.Helper()
		cpCtx := mergeTestContext([]string{"name", "row"})
		ic := &cpCtx.CpConfig.PipesConfig[0].InputChannel
		ic.Name, ic.Format, ic.BadRowsConfig, ic.ReadBatchSize = "input_row", format, nil, 4
		ic.SamplingRate, ic.SamplingMaxCount = rate, maxCount
		cpCtx.FileNamesCh = []chan FileName{make(chan FileName, len(files))}
		for _, f := range files {
			var path string
			if format == "csv" {
				path = csvFileOfRows(t, f.name, f.nRows)
			} else {
				path = parquetFileOfNamedRows(t, f.name, f.nRows)
			}
			cpCtx.FileNamesCh[0] <- FileName{LocalFileName: path, InFileKeyInfo: FileKeyInfo{key: "main/" + f.name}}
		}
		close(cpCtx.FileNamesCh[0])
		ch := make(chan []any, 100)
		if err := cpCtx.loadMainInput(ch, ic, nil); err != nil {
			t.Fatalf("%s, sampling_rate %d, sampling_max_count %d: %v", format, rate, maxCount, err)
		}
		var rows [][]any
		for row := range ch {
			rows = append(rows, row[:2])
		}
		return rows
	}

	for _, rate := range []int{0, 1, 2, 3, 5} {
		for _, maxCount := range []int{0, 2, 3, 5, 9, 100} {
			csvRows, parquetRows := read("csv", rate, maxCount), read("parquet", rate, maxCount)
			if len(csvRows) == 0 || !reflect.DeepEqual(csvRows, parquetRows) {
				t.Errorf("sampling_rate %d, sampling_max_count %d: csv kept %v, parquet %v", rate, maxCount, csvRows, parquetRows)
			}
		}
	}

	// Which rows both keep, when the count is reached part way through the
	// second file: the first file's rows 0, 2, 4 and 6 (4 rows, under the count),
	// the second file's row 0 (the node's 5th row, where its read stops), and
	// nothing of the third. The count caps the node's rows: until 2026-11-29 it
	// capped each file's read, and the node kept the second file's rows 0 to 8,
	// 9 rows in all.
	want := [][]any{{"a", "0"}, {"a", "2"}, {"a", "4"}, {"a", "6"}, {"b", "0"}}
	for _, format := range []string{"csv", "parquet"} {
		if got := read(format, 2, 5); !reflect.DeepEqual(got, want) {
			t.Errorf("%s, sampling_rate 2, sampling_max_count 5: kept %v, want %v", format, got, want)
		}
	}
}

// parquetFileOfNamedRows writes a parquet file holding the rows csvFileOfRows
// writes: two string columns, name and row, the i-th row being name,i.
func parquetFileOfNamedRows(t *testing.T, name string, nRows int) string {
	t.Helper()
	pool := memory.NewGoAllocator()
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "name", Type: arrow.BinaryTypes.String},
		{Name: "row", Type: arrow.BinaryTypes.String},
	}, nil)
	b := array.NewRecordBuilder(pool, schema)
	defer b.Release()
	for i := range nRows {
		b.Field(0).(*array.StringBuilder).Append(name)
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
