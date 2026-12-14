package compute_pipes

import (
	"bytes"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// The parquet and fixed-width readers read the main input's file with the main
// input channel's settings, and add the main input's columns to its rows (from
// the file's key, and the main input's added columns). A merge channel's file
// (FileName.ReadChannel) is read by the csv reader only (loadMergeInput), so
// these two refuse one: from 2026-11-29 to 2026-12-13 each carried a branch
// reading it with the merge channel's settings, which nothing reached, and a
// merge channel in another format than csv is refused at the start
// (validateMergeChannelFormats).

// readChannelTestContext is a node whose main input channel samples one row in
// 3, reads snappy and adds two columns to its rows: one from the file's key and
// one added input column.
func readChannelTestContext(format string) *ComputePipesContext {
	cpCtx := ComputePipesContextTestBuilder{
		AddionalInputHeaders: []string{"added"},
		Compression:          "snappy",
		CpipesMode:           "reducing",
		Format:               format,
		InputColumns:         []string{"name", "row", "part", "added"},
		PartFileKeyComponents: []CompiledPartFileComponent{
			{ColumnName: "part", Regex: regexp.MustCompile(`part=(\w+)`)}},
		SamplingRate: 3,
	}.build()
	return cpCtx
}

// mergeReadChannel samples one row in 2, at most 3 rows, uncompressed.
func mergeReadChannel(format string) *InputChannelConfig {
	return &InputChannelConfig{Name: "merge_in", Type: "stage",
		FileConfig:   FileConfig{Format: format, Compression: "none"},
		SamplingRate: 2, SamplingMaxCount: 3}
}

func TestTheParquetReaderReadsTheMainInputOnly(t *testing.T) {
	path := parquetFileOfNamedRows(t, "b", 7)
	read := func(readChannel *InputChannelConfig) ([][]any, error) {
		cpCtx := readChannelTestContext("parquet")
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		ch := make(chan []any, 20)
		_, err = cpCtx.ReadParquetFileV2(&FileName{LocalFileName: path, ReadChannel: readChannel,
			InFileKeyInfo: FileKeyInfo{key: "stage/part=p7/part0001"}}, f, 4, nil, nil, nil, ch)
		close(ch)
		var rows [][]any
		for row := range ch {
			rows = append(rows, row)
		}
		return rows, err
	}

	// A merge channel's file is refused, before any row.
	if rows, err := read(mergeReadChannel("parquet")); err == nil || len(rows) > 0 ||
		!strings.Contains(err.Error(), "merge channel 'merge_in'") {
		t.Errorf("a merge channel's file: read %v, %v; want a refusal naming the channel", rows, err)
	}
	// The main input's file: the main input channel's sampling, and its added columns.
	want := [][]any{{"b", "0", "p7", nil}, {"b", "3", "p7", nil}, {"b", "6", "p7", nil}}
	if rows, err := read(nil); err != nil || !reflect.DeepEqual(rows, want) {
		t.Errorf("the main input's file: read %v, %v; want %v", rows, err, want)
	}
}

func TestTheFixedWidthReaderReadsTheMainInputOnly(t *testing.T) {
	var data bytes.Buffer
	for i := range 7 {
		fmt.Fprintf(&data, "b%03d\n", i)
	}
	sp, err := buildFWSchemaProvider([]SchemaColumnSpec{{Name: "name", Length: 1}, {Name: "row", Length: 3}})
	if err != nil {
		t.Fatal(err)
	}

	// A merge channel's file is refused, before any row.
	cpCtx := readChannelTestContext("fixed_width")
	ch := make(chan []any, 20)
	_, _, err = cpCtx.ReadFixedWidthFile(&FileName{ReadChannel: mergeReadChannel("fixed_width"),
		InFileKeyInfo: FileKeyInfo{key: "stage/part=p7/part0001", size: data.Len()}},
		bytes.NewReader(data.Bytes()), sp.FixedWidthEncodingInfo(), nil, nil, ch, nil)
	close(ch)
	var rows [][]any
	for row := range ch {
		rows = append(rows, row)
	}
	if err == nil || len(rows) > 0 || !strings.Contains(err.Error(), "merge channel 'merge_in'") {
		t.Errorf("a merge channel's file: read %v, %v; want a refusal naming the channel", rows, err)
	}
}
