package compute_pipes

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/apache/arrow/go/v17/arrow"
	"github.com/apache/arrow/go/v17/arrow/array"
	"github.com/apache/arrow/go/v17/arrow/decimal128"
	"github.com/apache/arrow/go/v17/arrow/memory"
	"github.com/apache/arrow/go/v17/parquet/pqarrow"
)

// A parquet file's columns are read by name, in the channel's order, and each is
// converted with its own field's information: a decimal's scale, and its name in
// an error. Until 2026-12-11 the column at channel position j was converted with
// the file's field at position j, so when the file's columns were in another
// order a decimal was written with another field's scale, a value off by a
// power of ten, and an error named another column.

// decimalParquetFile writes a parquet file of the columns name (string), amount
// (decimal(10,2)) and rate (decimal(9,4)), in that order, and one row: "Ann",
// 123.45 and 0.0525.
func decimalParquetFile(t *testing.T) string {
	t.Helper()
	pool := memory.NewGoAllocator()
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "name", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "amount", Type: &arrow.Decimal128Type{Precision: 10, Scale: 2}, Nullable: true},
		{Name: "rate", Type: &arrow.Decimal128Type{Precision: 9, Scale: 4}, Nullable: true},
	}, nil)
	b := array.NewRecordBuilder(pool, schema)
	defer b.Release()
	b.Field(0).(*array.StringBuilder).Append("Ann")
	b.Field(1).(*array.Decimal128Builder).Append(decimal128.FromI64(12345))
	b.Field(2).(*array.Decimal128Builder).Append(decimal128.FromI64(525))
	record := b.NewRecord()
	defer record.Release()
	table := array.NewTableFromRecords(schema, []arrow.Record{record})
	defer table.Release()

	path := filepath.Join(t.TempDir(), "part0001.parquet")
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

func readParquetColumns(t *testing.T, path string, columns []string, casts []*CastToRdfTxtFnc) ([][]any, error) {
	t.Helper()
	cpCtx := ComputePipesContextTestBuilder{
		CpipesMode:   "reducing",
		Format:       "parquet",
		InputColumns: columns,
	}.build()
	fh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	ch := make(chan []any, 10)
	_, err = cpCtx.ReadParquetFileV2(&FileName{LocalFileName: path,
		InFileKeyInfo: FileKeyInfo{key: "main/" + filepath.Base(path)}}, fh, 4, casts, nil, nil, ch)
	close(ch)
	var got [][]any
	for row := range ch {
		got = append(got, row)
	}
	return got, err
}

func TestAParquetColumnIsConvertedWithItsOwnFieldInfo(t *testing.T) {
	path := decimalParquetFile(t)
	for _, tc := range []struct {
		columns []string
		want    []any
	}{
		{[]string{"name", "amount", "rate"}, []any{"Ann", "123.45", "0.0525"}},
		// amount at the position of name, a string: it was written with scale 0,
		// 12345.
		{[]string{"amount", "name"}, []any{"123.45", "Ann"}},
		// rate at the position of amount: it was written with scale 2, 5.25.
		{[]string{"name", "rate", "amount"}, []any{"Ann", "0.0525", "123.45"}},
		{[]string{"rate", "amount"}, []any{"0.0525", "123.45"}},
	} {
		got, err := readParquetColumns(t, path, tc.columns, nil)
		if err != nil {
			t.Fatalf("columns %v: %v", tc.columns, err)
		}
		if want := [][]any{tc.want}; !reflect.DeepEqual(got, want) {
			t.Errorf("columns %v: rows %v, want %v", tc.columns, got, want)
		}
	}
}

func TestAParquetConversionErrorNamesItsOwnColumn(t *testing.T) {
	path := decimalParquetFile(t)
	// name, a string the int cast refuses, read at position 1, where the file has
	// amount.
	_, err := readParquetColumns(t, path, []string{"rate", "name"},
		[]*CastToRdfTxtFnc{nil, NewCastToRdfTxtFnc("name", "int", new(false))})
	if err == nil {
		t.Fatal("the int cast of a name did not fail")
	}
	if !strings.Contains(err.Error(), "column 1 (name)") {
		t.Errorf("the error %q does not name the column read, name", err)
	}
}

// Each field's precision and scale are its own: a field that is not a decimal
// has none. Until 2026-12-11 a field after a decimal carried that decimal's
// precision and scale in the schema information the read saves.
func TestParquetSchemaInfoPrecisionAndScaleAreEachFieldsOwn(t *testing.T) {
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "amount", Type: &arrow.Decimal128Type{Precision: 10, Scale: 2}},
		{Name: "name", Type: arrow.BinaryTypes.String},
		{Name: "big", Type: &arrow.Decimal256Type{Precision: 40, Scale: 6}},
		{Name: "count", Type: arrow.PrimitiveTypes.Int64},
	}, nil)
	var got [][2]int32
	for _, f := range NewParquetSchemaInfo(schema).Fields {
		got = append(got, [2]int32{f.DecimalPrecision, f.DecimalScale})
	}
	if want := [][2]int32{{10, 2}, {0, 0}, {40, 6}, {0, 0}}; !reflect.DeepEqual(got, want) {
		t.Errorf("precision and scale by field %v, want %v", got, want)
	}
}
