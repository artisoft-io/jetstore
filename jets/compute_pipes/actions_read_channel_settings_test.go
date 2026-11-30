package compute_pipes

import (
	"bytes"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"testing"
)

// The parquet and fixed-width readers read a merge channel's file
// (FileName.ReadChannel) with that channel's settings, as the csv reader does,
// and its rows carry the file's columns only: the columns added to the main
// input's rows (from the file's key, and the main input's added columns) are the
// main input's. Until 2026-11-29 both read every file with the main input
// channel's settings (pipes_config[0].input_channel).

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

func TestTheParquetReaderReadsWithTheChannelsSettings(t *testing.T) {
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

	// The merge channel's file: its sampling, its columns only.
	want := [][]any{{"b", "0"}, {"b", "2"}, {"b", "4"}}
	if rows, err := read(mergeReadChannel("parquet")); err != nil || !reflect.DeepEqual(rows, want) {
		t.Errorf("a merge channel's file: read %v, %v; want %v", rows, err, want)
	}
	// The main input's file: the main input channel's sampling, and its added columns.
	want = [][]any{{"b", "0", "p7", nil}, {"b", "3", "p7", nil}, {"b", "6", "p7", nil}}
	if rows, err := read(nil); err != nil || !reflect.DeepEqual(rows, want) {
		t.Errorf("the main input's file: read %v, %v; want %v", rows, err, want)
	}
}

func TestTheFixedWidthReaderReadsWithTheChannelsSettings(t *testing.T) {
	var data bytes.Buffer
	for i := range 7 {
		fmt.Fprintf(&data, "b%03d\n", i)
	}
	sp, err := buildFWSchemaProvider([]SchemaColumnSpec{{Name: "name", Length: 1}, {Name: "row", Length: 3}})
	if err != nil {
		t.Fatal(err)
	}

	// The merge channel's file: uncompressed (the main input channel reads
	// snappy), its sampling, its columns only.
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
	want := [][]any{{"b", "000"}, {"b", "002"}, {"b", "004"}}
	if err != nil || !reflect.DeepEqual(rows, want) {
		t.Errorf("a merge channel's file: read %v, %v; want %v", rows, err, want)
	}
}
