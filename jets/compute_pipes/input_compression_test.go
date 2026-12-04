package compute_pipes

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/wsvalidate"
	"github.com/golang/snappy"
)

// A csv, headerless csv or fixed-width input is read in none, snappy, gzip or
// zip (inputCompressions), and a compressed one reads the rows its uncompressed
// source reads. A zip archive holding exactly one file is read as that file; one
// holding more, or none, is refused, naming the archive and the count. A
// compression no reader reads is refused by the reader, by the sharding start
// and by the save check. Added 2026-12-03, with gzip and zip.

// compressedInputRows is a csv body of n rows whose fields include a quoted
// delimiter, a quoted line break and a character outside ASCII, so that a
// decompressed read and a plain one have something to disagree on.
func compressedInputRows(n int) string {
	var b strings.Builder
	for i := range n {
		switch i % 4 {
		case 0:
			fmt.Fprintf(&b, "a%d,%d,plain\n", i, i)
		case 1:
			fmt.Fprintf(&b, "b%d,%d,\"with, comma\"\n", i, i)
		case 2:
			fmt.Fprintf(&b, "c%d,%d,\"two\nlines\"\n", i, i)
		default:
			fmt.Fprintf(&b, "é%d,%d,accent\n", i, i)
		}
	}
	return b.String()
}

// compressAs returns data in compression: gzip-members is two gzip members
// concatenated, as concatenating .gz files makes; zip is an archive holding
// data as its one file.
func compressAs(t *testing.T, compression string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	switch compression {
	case "none", "":
		return data
	case "snappy":
		w := snappy.NewBufferedWriter(&buf)
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	case "gzip":
		gzipMember(t, &buf, data)
	case "gzip-members":
		half := len(data) / 2
		gzipMember(t, &buf, data[:half])
		gzipMember(t, &buf, data[half:])
	case "zip":
		return zipOf(t, []zipEntry{{"export/input.csv", data}})
	default:
		t.Fatalf("no test compressor for %q", compression)
	}
	return buf.Bytes()
}

func gzipMember(t *testing.T, buf *bytes.Buffer, data []byte) {
	t.Helper()
	w := gzip.NewWriter(buf)
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

type zipEntry struct {
	name string
	data []byte // a name ending in "/" is a directory entry
}

func zipOf(t *testing.T, entries []zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// readCsvAs reads data, of format and compression, whole or as info says, with
// the csv reader, and returns the rows it sent.
func readCsvAs(format, compression string, data []byte, info FileKeyInfo) ([][]any, error) {
	cpCtx := ComputePipesContextTestBuilder{
		Compression:  compression,
		CpipesMode:   "reducing",
		Delimiter:    ',',
		Format:       format,
		InputColumns: []string{"name", "amount", "note"},
	}.build()
	cpCtx.Done = make(chan struct{})
	ch := make(chan []any, 100)
	collected := make(chan [][]any)
	go func() {
		var rows [][]any
		for row := range ch {
			rows = append(rows, row)
		}
		collected <- rows
	}()
	_, _, err := cpCtx.ReadCsvFile(&FileName{InFileKeyInfo: info}, bytes.NewReader(data), nil, nil, ch, nil)
	close(ch)
	return <-collected, err
}

func TestACompressedCsvReadsTheRowsOfItsSource(t *testing.T) {
	body := compressedInputRows(5000) // about 70 KB: several snappy chunks and gzip blocks
	for _, format := range []string{"csv", "headerless_csv"} {
		source := []byte(body)
		if format == "csv" {
			source = []byte("name,amount,note\n" + body)
		}
		want, err := readCsvAs(format, "none", source, FileKeyInfo{key: "in/f.csv", size: len(source)})
		if err != nil || len(want) != 5000 {
			t.Fatalf("%s, uncompressed: %d rows, %v; want 5000", format, len(want), err)
		}
		for _, compression := range []string{"snappy", "gzip", "gzip-members", "zip"} {
			data := compressAs(t, compression, source)
			read := compression
			if compression == "gzip-members" {
				read = "gzip"
			}
			got, err := readCsvAs(format, read, data, FileKeyInfo{key: "in/f." + compression, size: len(data)})
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s, %s: %d rows, %v; want the %d rows of the uncompressed source", format, compression,
					len(got), err, len(want))
			}
		}
	}
}

func TestACompressedFixedWidthFileReadsTheRowsOfItsSource(t *testing.T) {
	var b strings.Builder
	for i := range 4000 {
		fmt.Fprintf(&b, "%-6s%6d\n", fmt.Sprintf("n%d", i), i)
	}
	source := []byte(b.String())
	sp, err := buildFWSchemaProvider([]SchemaColumnSpec{{Name: "name", Length: 6}, {Name: "code", Length: 6}})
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
		cpCtx.Done = make(chan struct{})
		ch := make(chan []any, 5000)
		_, _, err := cpCtx.ReadFixedWidthFile(&FileName{InFileKeyInfo: info}, bytes.NewReader(data),
			sp.FixedWidthEncodingInfo(), nil, nil, ch, nil)
		close(ch)
		var rows [][]any
		for row := range ch {
			rows = append(rows, row)
		}
		return rows, err
	}
	want, err := read("none", source, FileKeyInfo{key: "in/f.txt", size: len(source)})
	if err != nil || len(want) != 4000 {
		t.Fatalf("uncompressed: %d rows, %v; want 4000", len(want), err)
	}
	for _, compression := range []string{"snappy", "gzip", "zip"} {
		data := compressAs(t, compression, source)
		got, err := read(compression, data, FileKeyInfo{key: "in/f." + compression, size: len(data)})
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %d rows, %v; want the %d rows of the uncompressed source", compression, len(got), err, len(want))
		}
		// A byte range of a compressed file is refused, naming the file.
		rows, err := read(compression, data, FileKeyInfo{key: "in/f." + compression, size: len(data), start: 0, end: 10})
		if err == nil || !strings.Contains(err.Error(), "in/f."+compression) || len(rows) != 0 {
			t.Errorf("%s, a byte range: %d rows, %v; want the refusal naming the file", compression, len(rows), err)
		}
	}
	if _, err := read("lz4", source, FileKeyInfo{key: "in/f.txt", size: len(source)}); err == nil ||
		!strings.Contains(err.Error(), "lz4") {
		t.Errorf("compression lz4: %v, want the refusal naming it", err)
	}
}

// The rows a compressed csv reads are the rows map_record maps: the same records
// out of map_record as from the uncompressed source.
func TestACompressedCsvMapsTheRecordsOfItsSource(t *testing.T) {
	source := []byte("name,amount,note\n" + compressedInputRows(400))
	mapped := func(compression string) [][]any {
		t.Helper()
		data := compressAs(t, compression, source)
		rows, err := readCsvAs("csv", compression, data, FileKeyInfo{key: "in/f", size: len(data)})
		if err != nil {
			t.Fatalf("%s: %v", compression, err)
		}
		outColumns := []string{"id", "amount", "note"}
		outMap := map[string]int{"id": 0, "amount": 1, "note": 2}
		sent := make(chan []any, len(rows)+1)
		outputCh := &OutputChannel{
			Name:    "out",
			Channel: sent,
			Columns: &outMap,
			Config:  &ChannelSpec{Name: "out", Columns: outColumns},
		}
		source := &InputChannel{
			Name:    "in",
			Columns: &map[string]int{"name": 0, "amount": 1, "note": 2},
			Config:  &ChannelSpec{Name: "in", Columns: []string{"name", "amount", "note"}},
		}
		spec := &TransformationSpec{
			Type:            "map_record",
			NewRecord:       true,
			MapRecordConfig: &MapRecordSpec{MaxErrorCount: 10},
			Columns: []TransformationColumnSpec{
				mapColumnSpec("id", "name", &MapExpression{RdfType: "text"}),
				mapColumnSpec("amount", "amount", &MapExpression{RdfType: "int"}),
				mapColumnSpec("note", "note", &MapExpression{RdfType: "text"}),
			},
		}
		ctx := &BuilderContext{done: make(chan struct{})}
		pipe, err := ctx.NewMapRecordTransformationPipe(source, outputCh, spec)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			record := append([]any{}, row...)
			if err := pipe.Apply(&record); err != nil {
				t.Fatalf("%s: Apply: %v", compression, err)
			}
		}
		close(sent)
		var out [][]any
		for r := range sent {
			out = append(out, r)
		}
		return out
	}
	want := mapped("none")
	if len(want) != 400 {
		t.Fatalf("uncompressed: map_record sent %d records, want 400", len(want))
	}
	for _, compression := range []string{"gzip", "zip"} {
		if got := mapped(compression); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: map_record sent %d records unlike the uncompressed source's %d", compression, len(got), len(want))
		}
	}
}

func TestAZipInputMustHoldExactlyOneFile(t *testing.T) {
	data := []byte("name,amount,note\na,1,x\nb,2,y\n")
	for _, c := range []struct {
		name    string
		entries []zipEntry
		want    string // "" to read both rows
	}{
		{"one file", []zipEntry{{"input.csv", data}}, ""},
		{"one file beside a directory entry", []zipEntry{{"export/", nil}, {"export/input.csv", data}}, ""},
		{"two files", []zipEntry{{"input.csv", data}, {"__MACOSX/._input.csv", []byte("x")}},
			"zip archive 'in/delivery.zip' holds 2 files (input.csv, __MACOSX/._input.csv)"},
		{"no file", []zipEntry{{"export/", nil}}, "zip archive 'in/delivery.zip' holds 0 files ()"},
	} {
		archive := zipOf(t, c.entries)
		rows, err := readCsvAs("csv", "zip", archive, FileKeyInfo{key: "in/delivery.zip", size: len(archive)})
		switch {
		case c.want == "" && (err != nil || len(rows) != 2):
			t.Errorf("%s: %d rows, %v; want 2 rows", c.name, len(rows), err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want) || len(rows) != 0):
			t.Errorf("%s: %d rows, %v; want the refusal %q", c.name, len(rows), err, c.want)
		}
	}
	// A file that is not a zip archive is refused, naming it.
	if _, err := readCsvAs("csv", "zip", data, FileKeyInfo{key: "in/plain.csv", size: len(data)}); err == nil ||
		!strings.Contains(err.Error(), "in/plain.csv") {
		t.Errorf("a plain file read as zip: %v, want the refusal naming it", err)
	}
	// Nor a file that is not gzip.
	if _, err := readCsvAs("csv", "gzip", data, FileKeyInfo{key: "in/plain.csv", size: len(data)}); err == nil ||
		!strings.Contains(err.Error(), "in/plain.csv") {
		t.Errorf("a plain file read as gzip: %v, want the refusal naming it", err)
	}
}

func TestTheCsvReaderRefusesAByteRangeOrAnUnknownCompression(t *testing.T) {
	source := []byte("name,amount,note\na,1,x\nb,2,y\n")
	for _, compression := range []string{"gzip", "zip"} {
		data := compressAs(t, compression, source)
		rows, err := readCsvAs("csv", compression, data, FileKeyInfo{key: "in/f", size: len(data), start: 6, end: len(data) - 1})
		if err == nil || !strings.Contains(err.Error(), "in/f") || !strings.Contains(err.Error(), "byte range") || len(rows) != 0 {
			t.Errorf("%s, a byte range: %d rows, %v; want the refusal naming the file", compression, len(rows), err)
		}
	}
	if _, err := readCsvAs("csv", "lz4", source, FileKeyInfo{key: "in/f", size: len(source)}); err == nil ||
		!strings.Contains(err.Error(), "lz4") || !strings.Contains(err.Error(), "gzip") {
		t.Errorf("compression lz4: %v, want the refusal naming it and the compressions read", err)
	}
}

// A compressed file larger than the shard's maximum size is one shard, the
// whole file, and that shard reads every row: the sharding choice for a
// compressed input (splitsFilesOf) carries a large file to completion on one
// node. The sizes are scaled down; the 1 GB measurement is in the pull request.
func TestALargeCompressedFileIsOneShardThatReadsEveryRow(t *testing.T) {
	const nRows = 60000
	source := []byte("name,amount,note\n" + compressedInputRows(nRows))
	want, err := readCsvAs("csv", "none", source, FileKeyInfo{key: "in/big.csv", size: len(source)})
	if err != nil || len(want) != nRows {
		t.Fatalf("uncompressed: %d rows, %v", len(want), err)
	}
	for _, compression := range []string{"snappy", "gzip", "zip"} {
		data := compressAs(t, compression, source)
		path := filepath.Join(t.TempDir(), "big")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		// Shards of a tenth of the file, at most a fifth, with a shard offset:
		// an uncompressed file of this size is split.
		shardSize, maxShardSize := int64(len(data)/10), int64(len(data)/5)
		objects := []*awsi.S3Object{{Key: "in/big", Size: int64(len(data))}}
		if _, n := assignFileShards(objects, "csv", "none", shardSize, maxShardSize, 1024, "s", 0); n < 2 {
			t.Fatalf("%s: an uncompressed file of this size is %d shards, want it split", compression, n)
		}
		rows, n := assignFileShards(objects, "csv", compression, shardSize, maxShardSize, 1024, "s", 0)
		if n != 1 || len(rows) != 1 || !reflect.DeepEqual(rows[0][3:5], []any{int64(0), int64(0)}) {
			t.Fatalf("%s: %d shards %v, want one shard, the whole file", compression, n, rows)
		}
		fh, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		info := FileKeyInfo{key: "in/big", size: int(rows[0][2].(int64)),
			start: int(rows[0][3].(int64)), end: int(rows[0][4].(int64))}
		cpCtx := ComputePipesContextTestBuilder{
			Compression: compression, CpipesMode: "reducing", Delimiter: ',', Format: "csv",
			InputColumns: []string{"name", "amount", "note"},
		}.build()
		cpCtx.Done = make(chan struct{})
		ch := make(chan []any, nRows+1)
		count, _, err := cpCtx.ReadCsvFile(&FileName{LocalFileName: path, InFileKeyInfo: info}, fh, nil, nil, ch, nil)
		fh.Close()
		close(ch)
		var got [][]any
		for row := range ch {
			got = append(got, row)
		}
		if err != nil || count != nRows || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the one shard read %d rows, %v; want the %d rows of the source", compression, count, err, nRows)
		}
	}
}

// The sharding start's settings of a compressed input: gzip and zip are not
// split, as snappy is not, and a compression no reader reads stops the start.
func TestTheShardingStartRefusesAnUnknownCompression(t *testing.T) {
	for _, compression := range []string{"none", "", "snappy", "gzip", "zip"} {
		if err := checkShardingCompression("input_row", "csv", compression); err != nil {
			t.Errorf("compression %q: %v, want none", compression, err)
		}
	}
	err := checkShardingCompression("input_row", "fixed_width", "lz4")
	if err == nil || !strings.Contains(err.Error(), "'lz4'") || !strings.Contains(err.Error(), "input_row") {
		t.Errorf("compression lz4: %v, want the refusal naming it and the channel", err)
	}
	// A parquet file carries its own compression: the channel's is not read.
	if err := checkShardingCompression("input_row", "parquet", "lz4"); err != nil {
		t.Errorf("parquet: %v, want none", err)
	}
	for _, compression := range []string{"gzip", "zip"} {
		if doSplit, _ := splitsFilesOf("csv", compression, 100); doSplit {
			t.Errorf("%s: a file is split into byte ranges, want it read whole", compression)
		}
	}
}

// The header detections the sharding start makes on the first file read it
// decompressed, gzip and zip as snappy.
func TestTheStartDetectsHeadersOfACompressedFile(t *testing.T) {
	var b strings.Builder
	b.WriteString("name|amount|note\n")
	for i := range 3000 {
		fmt.Fprintf(&b, "n%d|%d|note é %d\n", i, i, i)
	}
	source := []byte(b.String())
	for _, compression := range []string{"none", "snappy", "gzip", "zip"} {
		path := filepath.Join(t.TempDir(), "first")
		if err := os.WriteFile(path, compressAs(t, compression, source), 0o644); err != nil {
			t.Fatal(err)
		}
		fh, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		sep, err := DetectCsvDelimitor(fh, compression)
		if err != nil || sep != '|' {
			t.Errorf("%s: delimiter %q, %v; want '|'", compression, rune(sep), err)
		}
		encoding, err := DetectFileEncoding(fh, compression, '|')
		if err != nil || encoding != "UTF-8" {
			t.Errorf("%s: encoding %q, %v; want UTF-8", compression, encoding, err)
		}
		headers, err := GetRawHeadersCsv(fh, "in/first", "csv", compression, '|', encoding, 0, true, false, false)
		if err != nil || !reflect.DeepEqual(headers, []string{"name", "amount", "note"}) {
			t.Errorf("%s: headers %v, %v", compression, headers, err)
		}
		fh.Close()
	}
}

// The save check refuses a compression no reader reads on an input channel or a
// schema provider, and a compression no writer writes on an output channel; it
// accepts gzip and zip on an input.
func TestTheSaveCheckRefusesAnUnknownCompression(t *testing.T) {
	doc := func(inputCompression, spCompression, outputCompression string) string {
		return fmt.Sprintf(`{"cluster_config": {},
		  "schema_providers": [{"key": "sp", "format": "csv", "compression": %q}],
		  "conditional_pipes_config": [{"step_name": "s", "pipes_config": [{"type": "fan_out",
		    "input_channel": {"type": "input", "name": "input_row", "compression": %q},
		    "apply": [{"type": "map_record", "output_channel": {"type": "stage", "name": "o", "write_step_id": "w",
		      "compression": %q}}]}]}]}`, spCompression, inputCompression, outputCompression)
	}
	for what, c := range map[string]struct{ content, want string }{
		"gzip in":               {doc("gzip", "", ""), ""},
		"zip in, by the schema": {doc("", "zip", "snappy"), ""},
		"snappy everywhere":     {doc("snappy", "snappy", "snappy"), ""},
		"lz4 in":                {doc("lz4", "", ""), "input_channel 'input_row' (step 0, pipe 0) has compression 'lz4'"},
		"lz4 in the schema":     {doc("", "lz4", ""), "schema_provider 'sp' has compression 'lz4'"},
		"gzip out":              {doc("", "", "gzip"), "output_channel 'o' (step 0, pipe 0) has compression 'gzip', which JetStore does not write"},
	} {
		errs := wsvalidate.ErrorsOnly(ValidateConfigDocument(c.content))
		switch {
		case c.want == "" && len(errs) > 0:
			t.Errorf("%s: %+v, want no error", what, errs)
		case c.want != "" && (len(errs) != 1 || errs[0].Code != "cpipes_config_compression" ||
			!strings.Contains(errs[0].Message, c.want)):
			t.Errorf("%s: %+v, want one cpipes_config_compression naming %q", what, errs, c.want)
		}
	}
}
