package compute_pipes

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/apache/arrow/go/v17/arrow"
	"github.com/apache/arrow/go/v17/arrow/array"
	"github.com/apache/arrow/go/v17/arrow/memory"
	"github.com/apache/arrow/go/v17/parquet/pqarrow"
	"github.com/artisoft-io/jetstore/jets/schema"
)

// A parquet file whose own schema repeats a field name: the main input's
// columns are made unique (a second a is a_2), from the declared columns or
// from the first file's schema, and every file of the run is read under those
// names. Until 2026-12-13 a read selected each column by the name the file
// gives it, so a_2 named no field: the run's second file failed with "column
// a_2 is not found", and a declared a_2 could not be read at all.

// repeatedFieldParquetFile writes a parquet file of the string fields named
// fields, one row, the value of field i being values[i].
func repeatedFieldParquetFile(t *testing.T, name string, fields, values []string) string {
	t.Helper()
	pool := memory.NewGoAllocator()
	arrowFields := make([]arrow.Field, len(fields))
	for i, f := range fields {
		arrowFields[i] = arrow.Field{Name: f, Type: arrow.BinaryTypes.String, Nullable: true}
	}
	sc := arrow.NewSchema(arrowFields, nil)
	b := array.NewRecordBuilder(pool, sc)
	defer b.Release()
	for i, v := range values {
		b.Field(i).(*array.StringBuilder).Append(v)
	}
	record := b.NewRecord()
	defer record.Release()
	table := array.NewTableFromRecords(sc, []arrow.Record{record})
	defer table.Release()
	path := filepath.Join(t.TempDir(), name)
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

func TestEveryParquetFileIsReadUnderTheRunsUniqueColumnNames(t *testing.T) {
	fields := []string{"a", "b", "a"}
	first := repeatedFieldParquetFile(t, "part0001.parquet", fields, []string{"A1", "B1", "A2"})
	second := repeatedFieldParquetFile(t, "part0002.parquet", fields, []string{"a1", "b1", "a2"})
	// The run's columns from the first file's schema, as the sharding step
	// makes them: unique, the originals kept.
	columns := schema.NewHeadersUniquefied(fields).UniqueHeaders
	if want := []string{"a", "b", "a_2"}; !reflect.DeepEqual(columns, want) {
		t.Fatalf("the run's columns are %v, want %v", columns, want)
	}
	for _, c := range []struct {
		what    string
		path    string
		columns []string
		want    []any
	}{
		{"the first file, every column", first, columns, []any{"A1", "B1", "A2"}},
		{"the second file, every column", second, columns, []any{"a1", "b1", "a2"}},
		{"the second field named a alone", second, []string{"a_2"}, []any{"a2"}},
		{"in another order", second, []string{"a_2", "b", "a"}, []any{"a2", "b1", "a1"}},
	} {
		got, err := readParquetColumns(t, c.path, c.columns, nil)
		if err != nil {
			t.Errorf("%s: the read failed: %v", c.what, err)
			continue
		}
		if want := [][]any{c.want}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: rows %v, want %v", c.what, got, want)
		}
	}
	// A file with one field named a has no a_2: the read fails, naming it.
	single := repeatedFieldParquetFile(t, "part0003.parquet", []string{"a", "b"}, []string{"x", "y"})
	if got, err := readParquetColumns(t, single, columns, nil); err == nil || !strings.Contains(err.Error(), "a_2") {
		t.Errorf("a file with one field named a: rows %v, error %v; want the read to fail naming a_2", got, err)
	}
	// A field whose own name is a_2 is read as itself, as before.
	literal := repeatedFieldParquetFile(t, "part0004.parquet", []string{"a", "a", "a_2"}, []string{"x", "y", "z"})
	if got, err := readParquetColumns(t, literal, []string{"a_2"}, nil); err != nil || !reflect.DeepEqual(got, [][]any{{"z"}}) {
		t.Errorf("a field named a_2: rows %v, error %v; want [[z]]", got, err)
	}
}
