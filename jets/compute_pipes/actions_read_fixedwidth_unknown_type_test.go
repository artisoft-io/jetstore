package compute_pipes

import (
	"bytes"
	"log"
	"os"
	"reflect"
	"strings"
	"testing"
)

// A fixed-width line whose record type has no columns is not loaded, and is
// counted: a bad record, and a count by record type the read logs. It was
// skipped with nothing said outside a debug-mode run, so a sender adding a
// record type lost its lines without a count.

// unknownTypeEncoding: the record type in the first three characters; MBR and CLM
// have columns, every other type does not.
func unknownTypeEncoding() *FixedWidthEncodingInfo {
	rt := &FixedWidthColumn{Start: 0, End: 3, ColumnName: "rt"}
	return &FixedWidthEncodingInfo{
		RecordTypeColumn: rt,
		ColumnsMap: map[string]*[]*FixedWidthColumn{
			"MBR": {{Start: 0, End: 3, ColumnName: "MBR.rt"}, {Start: 3, End: 8, ColumnName: "MBR.id"}},
			"CLM": {{Start: 0, End: 3, ColumnName: "CLM.rt"}, {Start: 3, End: 9, ColumnName: "CLM.amount"}},
		},
		ColumnsOffsetMap: map[string]int{"MBR": 0, "CLM": 2},
		RecordTypeList:   []string{"MBR", "CLM"},
	}
}

func readUnknownTypeFile(t *testing.T, data string, badRows *BadRowsChannel,
	unknown map[string]int64) (int64, int64, string, error) {
	t.Helper()
	cpCtx := ComputePipesContextTestBuilder{
		Compression:  "none",
		CpipesMode:   "sharding",
		Format:       "fixed_width",
		InputColumns: []string{"MBR.rt", "MBR.id", "CLM.rt", "CLM.amount"},
	}.build()
	out := make(chan []any, 50)
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	count, bad, err := cpCtx.readFixedWidthFile(
		&FileName{InFileKeyInfo: FileKeyInfo{key: "in/deliveries/file.txt", size: len(data)}},
		strings.NewReader(data), unknownTypeEncoding(), nil, nil, out, badRows, unknown)
	close(out)
	return count, bad, logged.String(), err
}

func TestFixedWidthUnknownRecordTypeIsCounted(t *testing.T) {
	data := "HDR20261204\n" +
		"MBR00001\n" +
		"CLM000150\n" +
		"XYZnew type\n" +
		"MBR00002\n" +
		"XYZnew type\n" +
		"TRL000002\n"
	unknown := make(map[string]int64)
	count, bad, logged, err := readUnknownTypeFile(t, data, nil, unknown)
	if err != nil {
		t.Fatalf("an unknown record type is not an error: %v", err)
	}
	if count != 3 {
		t.Errorf("loaded %d records, want 3", count)
	}
	if bad != 4 {
		t.Errorf("bad records %d, want the 4 lines of a record type with no columns", bad)
	}
	if want := map[string]int64{"HDR": 1, "XYZ": 2, "TRL": 1}; !reflect.DeepEqual(unknown, want) {
		t.Errorf("by record type %v, want %v", unknown, want)
	}
	for _, w := range []string{"WARNING", "in/deliveries/file.txt", "4 line(s) not loaded",
		"'HDR': 1, 'TRL': 1, 'XYZ': 2"} {
		if !strings.Contains(logged, w) {
			t.Errorf("the log does not say %q:\n%s", w, logged)
		}
	}
	// ReadFixedWidthFile counts them the same.
	cpCtx := ComputePipesContextTestBuilder{Compression: "none", CpipesMode: "sharding", Format: "fixed_width",
		InputColumns: []string{"MBR.rt", "MBR.id", "CLM.rt", "CLM.amount"}}.build()
	out := make(chan []any, 50)
	if _, b, _ := cpCtx.ReadFixedWidthFile(&FileName{InFileKeyInfo: FileKeyInfo{key: "k", size: len(data)}},
		strings.NewReader(data), unknownTypeEncoding(), nil, nil, out, nil); b != 4 {
		t.Errorf("ReadFixedWidthFile: bad records %d, want 4", b)
	}
}

// The lines are counted, not written to the bad rows channel: a layout may leave
// a record type out on purpose, and its bad rows file is for rows that failed.
func TestFixedWidthUnknownRecordTypeIsNotABadRowLine(t *testing.T) {
	badRows := &BadRowsChannel{OutputCh: make(chan []byte, 10)}
	_, bad, _, err := readUnknownTypeFile(t, "HDR\nMBR00001\nTRL\n", badRows, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bad != 2 {
		t.Errorf("bad records %d, want 2", bad)
	}
	if n := len(badRows.OutputCh); n != 0 {
		t.Errorf("%d line(s) written to the bad rows channel, want none", n)
	}
}

// A file whose every record type has columns logs nothing and counts nothing.
func TestFixedWidthKnownRecordTypesSayNothing(t *testing.T) {
	unknown := make(map[string]int64)
	count, bad, logged, err := readUnknownTypeFile(t, "MBR00001\nCLM000150\n", nil, unknown)
	if err != nil || count != 2 || bad != 0 || len(unknown) != 0 {
		t.Errorf("count %d, bad %d, err %v, unknown %v; want 2, 0, nil, none", count, bad, err, unknown)
	}
	if strings.Contains(logged, "not loaded") {
		t.Errorf("logged a skip that did not happen:\n%s", logged)
	}
}

// A node that loaded nothing but lines of a record type with no columns (a
// header and a trailer only) is not failed; one with other bad rows is.
func TestOnlyBadRowsErrorLeavesUnknownRecordTypesOut(t *testing.T) {
	if err := onlyBadRowsError(1, 0, 2, 2); err != nil {
		t.Errorf("header and trailer only: %v", err)
	}
	if err := onlyBadRowsError(1, 0, 3, 2); err == nil {
		t.Error("a node with another bad row and nothing loaded is not failed")
	}
	if err := onlyBadRowsError(1, 5, 3, 0); err != nil {
		t.Errorf("a node that loaded rows: %v", err)
	}
}
