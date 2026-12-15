package compute_pipes

import (
	"bytes"
	"encoding/binary"
	"os"
	"reflect"
	"strings"
	"testing"
)

// recordingReader is a parquet file in memory that records what is read of it.
type recordingReader struct {
	*bytes.Reader
	lowest int64
}

func (r *recordingReader) ReadAt(p []byte, off int64) (int, error) {
	r.lowest = min(r.lowest, off)
	return r.Reader.ReadAt(p, off)
}

// The sharding start reads the columns of the run's first parquet file from
// its footer only, as a node takes them from its first file.
func TestTheStartReadsTheFirstParquetFilesColumnsFromItsFooter(t *testing.T) {
	path := repeatedFieldParquetFile(t, "part0001.parquet", []string{"id", "name", "id"}, []string{"1", "n", "2"})
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r := &recordingReader{Reader: bytes.NewReader(b), lowest: int64(len(b))}
	columns, err := parquetFileColumns(r, "in/part0001.parquet")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"id", "name", "id"}; !reflect.DeepEqual(columns, want) {
		t.Errorf("columns %v, want %v", columns, want)
	}
	footer := int64(binary.LittleEndian.Uint32(b[len(b)-8:len(b)-4])) + 8
	if r.lowest < int64(len(b))-footer {
		t.Errorf("read from offset %d of a %d-byte file whose footer is its last %d bytes", r.lowest, len(b), footer)
	}
	if _, err := parquetFileColumns(&recordingReader{Reader: bytes.NewReader([]byte("not a parquet file"))},
		"in/x.parquet"); err == nil || !strings.Contains(err.Error(), "'in/x.parquet'") {
		t.Errorf("a file that is not parquet: %v", err)
	}
}

// Every node of a parquet main input with no columns declared takes the
// columns of the run's first file, which the sharding start read, in their
// order: its own first file with the same columns in another order is read
// into them, and the schema it hands over is in their order. A node whose
// files do not have them refuses its first file, naming the run's. Until
// 2026-12-14 each node took its own first file's columns.
func TestEveryParquetNodeTakesTheRunsFirstFileColumns(t *testing.T) {
	runFirst := &parquetFirstFile{key: "in/part0000.parquet", columns: []string{"a", "b"}}
	swapped := repeatedFieldParquetFile(t, "part0001.parquet", []string{"b", "a"}, []string{"b1", "a1"})
	res := loadParquetMainInput(t, parquetLoadCase{runFirst: runFirst, files: []string{swapped}})
	if res.loaderErr != nil || res.ircErr != nil {
		t.Fatalf("the read: %v, the columns: %v", res.loaderErr, res.ircErr)
	}
	if want := []string{"a", "b"}; !reflect.DeepEqual(res.columns, want) || !reflect.DeepEqual(res.schema, want) {
		t.Errorf("the node's columns %v and schema %v, want the run's %v", res.columns, res.schema, want)
	}
	if want := [][]any{{"a1", "b1"}}; !reflect.DeepEqual(res.rows, want) {
		t.Errorf("rows %v, want %v", res.rows, want)
	}

	// Without the run's columns, as from a start before 2026-12-14: the node's own.
	res = loadParquetMainInput(t, parquetLoadCase{files: []string{swapped}})
	if want := []string{"b", "a"}; res.loaderErr != nil || !reflect.DeepEqual(res.columns, want) {
		t.Errorf("no run columns: columns %v, error %v; want %v", res.columns, res.loaderErr, want)
	}

	other := repeatedFieldParquetFile(t, "part0002.parquet", []string{"c", "d"}, []string{"c1", "d1"})
	res = loadParquetMainInput(t, parquetLoadCase{runFirst: runFirst, files: []string{other}})
	if res.loaderErr == nil || !strings.Contains(res.loaderErr.Error(), "'in/part0002.parquet' has other columns") ||
		!strings.Contains(res.loaderErr.Error(), "'in/part0000.parquet'") || !strings.Contains(res.loaderErr.Error(), "it has 'c', 'd'") ||
		len(res.rows) != 0 {
		t.Errorf("a node whose files differ wholly from the run's first: rows %v, error %v", res.rows, res.loaderErr)
	}

	// Columns declared: the run's first file's columns are not read or checked.
	res = loadParquetMainInput(t, parquetLoadCase{declared: []string{"c"}, runFirst: runFirst, files: []string{other}})
	if res.loaderErr != nil || !reflect.DeepEqual(res.rows, [][]any{{"c1"}}) {
		t.Errorf("columns declared: rows %v, error %v", res.rows, res.loaderErr)
	}
}

// The schema's fields in the order of the run's columns, and unchanged when
// the names differ or repeat.
func TestParquetSchemaInfoInColumnOrder(t *testing.T) {
	psi := &ParquetSchemaInfo{Fields: []*FieldInfo{{Name: "b", Type: "utf8"}, {Name: "a", Type: "int64"}}}
	got := psi.inColumnOrder([]string{"a", "b"})
	if got == psi || !reflect.DeepEqual(got.Columns(), []string{"a", "b"}) || got.Fields[0].Type != "int64" {
		t.Errorf("reordered: %v", got.Columns())
	}
	for _, c := range [][]string{{"b", "a"}, {"a", "c"}, {"a"}} {
		if psi.inColumnOrder(c) != psi {
			t.Errorf("%v: the schema was replaced", c)
		}
	}
	rep := &ParquetSchemaInfo{Fields: []*FieldInfo{{Name: "a"}, {Name: "a"}}}
	if rep.inColumnOrder([]string{"a", "a"}) != rep {
		t.Error("a repeated name: the schema was replaced")
	}
}
