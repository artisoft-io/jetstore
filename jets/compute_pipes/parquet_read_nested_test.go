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
)

// A parquet file's columns are selected by the file's leaf columns, which the
// arrow record reader takes, not by its top-level fields: a struct or a list is
// one field and holds one leaf per primitive inside it. Until 2026-12-13 the
// field's position was passed as a leaf's, so a nested column before a selected
// one made the read take another column, or the nested column's own leaf.

// nestedParquetFile writes a parquet file of the columns id (string), addr (a
// struct of city and zip), tags (a list of strings), name (string) and amount
// (int64), in that order, and two rows.
func nestedParquetFile(t *testing.T) string {
	t.Helper()
	pool := memory.NewGoAllocator()
	addrType := arrow.StructOf(
		arrow.Field{Name: "city", Type: arrow.BinaryTypes.String, Nullable: true},
		arrow.Field{Name: "zip", Type: arrow.BinaryTypes.String, Nullable: true},
	)
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "id", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "addr", Type: addrType, Nullable: true},
		{Name: "tags", Type: arrow.ListOf(arrow.BinaryTypes.String), Nullable: true},
		{Name: "name", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "amount", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
	}, nil)
	b := array.NewRecordBuilder(pool, schema)
	defer b.Release()
	for i, row := range []struct{ id, city, zip, tag, name string }{
		{"1", "Montreal", "H2X", "a", "Ann"},
		{"2", "Quebec", "G1R", "b", "Bob"},
	} {
		b.Field(0).(*array.StringBuilder).Append(row.id)
		sb := b.Field(1).(*array.StructBuilder)
		sb.Append(true)
		sb.FieldBuilder(0).(*array.StringBuilder).Append(row.city)
		sb.FieldBuilder(1).(*array.StringBuilder).Append(row.zip)
		lb := b.Field(2).(*array.ListBuilder)
		lb.Append(true)
		lb.ValueBuilder().(*array.StringBuilder).Append(row.tag)
		b.Field(3).(*array.StringBuilder).Append(row.name)
		b.Field(4).(*array.Int64Builder).Append(int64(100 * (i + 1)))
	}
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

func TestParquetColumnsAfterANestedColumnAreReadByName(t *testing.T) {
	path := nestedParquetFile(t)
	for _, tc := range []struct {
		columns []string
		want    [][]any
	}{
		// name is field 3 and leaf 4 (id, addr.city, addr.zip, tags.element,
		// name): read as leaf 3, tags' element, until 2026-12-13.
		{[]string{"name"}, [][]any{{"Ann"}, {"Bob"}}},
		{[]string{"name", "amount"}, [][]any{{"Ann", "100"}, {"Bob", "200"}}},
		{[]string{"amount", "id"}, [][]any{{"100", "1"}, {"200", "2"}}},
	} {
		got, err := readParquetColumns(t, path, tc.columns, nil)
		if err != nil {
			t.Fatalf("columns %v: %v", tc.columns, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("columns %v: rows %v, want %v", tc.columns, got, tc.want)
		}
	}
}

// A nested column that is selected is read whole, as a read of the whole file
// reads it: the struct's or the list's text.
func TestASelectedNestedParquetColumnIsReadWhole(t *testing.T) {
	path := nestedParquetFile(t)
	whole, err := readParquetColumns(t, path, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(whole) != 2 || len(whole[0]) != 5 {
		t.Fatalf("the whole file read as %v", whole)
	}
	got, err := readParquetColumns(t, path, []string{"tags", "addr", "name"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range got {
		if want := []any{whole[i][2], whole[i][1], whole[i][3]}; !reflect.DeepEqual(got[i], want) {
			t.Errorf("row %d: %v, want %v as the whole file reads it", i, got[i], want)
		}
	}
	if s, _ := got[0][1].(string); !strings.Contains(s, "Montreal") || !strings.Contains(s, "H2X") {
		t.Errorf("the struct column read as %q, want its two members", got[0][1])
	}
}
