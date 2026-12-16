package compute_pipes

import (
	"reflect"
	"strings"
	"testing"
)

// A typed fixed-width file of several record types casts each record type's
// columns by their own channel columns: the cast of column i of a record type is
// the one at that record type's offset plus i, the position its value takes in
// the record. Until 2026-12-11 it was the cast at i, the first record type's, so
// every record type after the first was cast by the first one's columns: a wrong
// value, or a read that failed on a value of another column's type.

func TestFixedWidthCastsEachRecordTypeByItsOwnColumns(t *testing.T) {
	// Record type H: H, a 3-digit count, a 5-character name.
	// Record type D: D, a 5-character code, a 6-character amount.
	enc := &FixedWidthEncodingInfo{
		RecordTypeColumn: &FixedWidthColumn{Start: 0, End: 1, ColumnName: "type"},
		ColumnsMap: map[string]*[]*FixedWidthColumn{
			"H": {{Start: 0, End: 1, ColumnName: "H.type"}, {Start: 1, End: 4, ColumnName: "H.count"},
				{Start: 4, End: 9, ColumnName: "H.name"}},
			"D": {{Start: 0, End: 1, ColumnName: "D.type"}, {Start: 1, End: 6, ColumnName: "D.code"},
				{Start: 6, End: 12, ColumnName: "D.amount"}},
		},
		ColumnsOffsetMap: map[string]int{"H": 0, "D": 3},
		RecordTypeList:   []string{"H", "D"},
	}
	columns := []string{"H.type", "H.count", "H.name", "D.type", "D.code", "D.amount"}
	casts := []*CastToRdfTxtFnc{
		NewCastToRdfTxtFnc("H.type", "text", new(false)),
		NewCastToRdfTxtFnc("H.count", "int", new(false)),
		NewCastToRdfTxtFnc("H.name", "text", new(false)),
		NewCastToRdfTxtFnc("D.type", "text", new(false)),
		NewCastToRdfTxtFnc("D.code", "text", new(false)),
		NewCastToRdfTxtFnc("D.amount", "double", new(false)),
	}
	cpCtx := ComputePipesContextTestBuilder{
		Compression:  "none",
		CpipesMode:   "sharding",
		Format:       "fixed_width",
		InputColumns: columns,
	}.build()

	read := func(data string) ([][]any, error) {
		out := make(chan []any, 10)
		_, _, err := cpCtx.ReadFixedWidthFile(&FileName{InFileKeyInfo: FileKeyInfo{key: "k", size: len(data)}},
			strings.NewReader(data), enc, casts, nil, out, nil)
		close(out)
		var records [][]any
		for r := range out {
			records = append(records, r)
		}
		return records, err
	}

	// The D record's code is text and its amount a double: read by the H
	// record's casts, the code "00012" was an int, 12, and the amount text.
	records, err := read("H007Alice\nD00012 12.50\n")
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{
		{"H", 7, "Alice", nil, nil, nil},
		{nil, nil, nil, "D", "00012", 12.5},
	}
	if !reflect.DeepEqual(records, want) {
		t.Errorf("records %#v, want %#v", records, want)
	}

	// A D record whose code is not an integer was a failed read: it was cast by
	// the H record's count column.
	if _, err := read("D AB12 99.00\n"); err != nil {
		t.Errorf("a D record failed to read, cast by another record type's columns: %v", err)
	}
}
