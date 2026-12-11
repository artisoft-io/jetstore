package compute_pipes

import (
	"reflect"
	"strings"
	"testing"
)

// A field the end of a right-trimmed line cuts short is read up to the line's
// end: a sender that trims trailing spaces writes a value shorter than its last
// field, and it read as null. Under enforce_row_min_length the line is still a
// bad row.

func readTrimmedFixedWidth(t *testing.T, data string, enforceMin bool) ([][]any, int64, error) {
	t.Helper()
	enc := &FixedWidthEncodingInfo{
		ColumnsMap: map[string]*[]*FixedWidthColumn{
			"": {{Start: 0, End: 3, ColumnName: "id"}, {Start: 3, End: 13, ColumnName: "name"},
				{Start: 13, End: 18, ColumnName: "code"}},
		},
		ColumnsOffsetMap: map[string]int{"": 0},
	}
	cpCtx := ComputePipesContextTestBuilder{
		Compression:         "none",
		CpipesMode:          "sharding",
		Format:              "fixed_width",
		InputColumns:        []string{"id", "name", "code"},
		EnforceRowMinLength: enforceMin,
	}.build()
	out := make(chan []any, 10)
	_, bad, err := cpCtx.ReadFixedWidthFile(&FileName{InFileKeyInfo: FileKeyInfo{key: "k", size: len(data)}},
		strings.NewReader(data), enc, nil, nil, out, nil)
	close(out)
	var records [][]any
	for r := range out {
		records = append(records, r)
	}
	return records, bad, err
}

func TestFixedWidthFieldCutShortByTheLineIsRead(t *testing.T) {
	data := "001Ann       AB   \n" + // padded
		"002Bob       AB\n" + // trimmed inside the last field
		"003Carl\n" + // trimmed inside the second field, the last field absent
		"004Dee       \n" // trimmed at the last field's start
	records, _, err := readTrimmedFixedWidth(t, data, false)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{{"001", "Ann", "AB"}, {"002", "Bob", "AB"}, {"003", "Carl", nil}, {"004", "Dee", nil}}
	if !reflect.DeepEqual(records, want) {
		t.Errorf("records %v, want %v", records, want)
	}
}

func TestFixedWidthShortLineIsStillABadRowWhenLengthIsEnforced(t *testing.T) {
	_, _, err := readTrimmedFixedWidth(t, "001Ann       AB   \n002Bob       AB\n", true)
	if err == nil || !strings.Contains(err.Error(), "Line too short") {
		t.Errorf("err %v, want the short line refused", err)
	}
}
