package compute_pipes

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/golang/snappy"
)

// The fixed-width reader reads the compressions the csv reader reads: none and
// snappy, a snappy file whole, never a byte range of one. Until 2026-11-29 it
// ignored the channel's compression and read a snappy file's compressed bytes as
// fixed-width rows.
func TestTheFixedWidthReaderReadsASnappyFile(t *testing.T) {
	const raw = "aaaaabbb\nccccc 12\nddddd 34\n"
	want := [][]any{{"aaaaa", "bbb"}, {"ccccc", "12"}, {"ddddd", "34"}}
	var compressed bytes.Buffer
	w := snappy.NewBufferedWriter(&compressed)
	if _, err := w.Write([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	sp, err := buildFWSchemaProvider([]SchemaColumnSpec{{Name: "name", Length: 5}, {Name: "code", Length: 3}})
	if err != nil {
		t.Fatal(err)
	}
	read := func(compression string, data []byte, info FileKeyInfo) ([][]any, error) {
		cpCtx := ComputePipesContextTestBuilder{
			Compression:  compression,
			CpipesMode:   "reducing",
			Format:       "fixed_width",
			InputColumns: []string{"name", "code"},
		}.build()
		ch := make(chan []any, 10)
		_, _, err := cpCtx.ReadFixedWidthFile(&FileName{InFileKeyInfo: info}, bytes.NewReader(data),
			sp.FixedWidthEncodingInfo(), nil, nil, ch, nil)
		close(ch)
		var rows [][]any
		for row := range ch {
			rows = append(rows, row)
		}
		return rows, err
	}

	for _, c := range []struct {
		compression string
		data        []byte
	}{
		{"none", []byte(raw)},
		{"", []byte(raw)},
		{"snappy", compressed.Bytes()},
	} {
		rows, err := read(c.compression, c.data, FileKeyInfo{key: "in/part0001", size: len(c.data)})
		if err != nil || !reflect.DeepEqual(rows, want) {
			t.Errorf("compression %q: rows %v, %v; want %v", c.compression, rows, err, want)
		}
	}

	// A byte range of a snappy file is refused, naming the file.
	rows, err := read("snappy", compressed.Bytes(),
		FileKeyInfo{key: "in/part0001", size: compressed.Len(), start: 0, end: 10})
	if err == nil || !strings.Contains(err.Error(), "in/part0001") || len(rows) != 0 {
		t.Errorf("a byte range of a snappy file: %d rows, %v; want the refusal naming the file", len(rows), err)
	}
	// A compression no reader reads is refused. It was gzip until 2026-12-03,
	// when gzip and zip joined none and snappy (input_compression_test.go).
	if _, err := read("lz4", []byte(raw), FileKeyInfo{key: "in/part0001", size: len(raw)}); err == nil ||
		!strings.Contains(err.Error(), "lz4") {
		t.Errorf("compression lz4: %v, want the refusal naming it", err)
	}
}
