package compute_pipes

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/csv"
)

// A pipeline naming jets:source_position among the input_row columns has each
// record of its main input carry the byte offset of the record's first byte in
// its (decompressed) file. These tests read a file whole and in the byte ranges
// the sharding start cuts it into (assignShardInfo, with a small shard size),
// and check that every record is read once and that reading the file from its
// position gives the record back.

// sourcePositionRead is one record as read: its fields and its position.
type sourcePositionRead struct {
	fields   []string
	position int64
}

// sourcePositionCsvBuilder is the context of a sharding step reading a csv
// file whose input_row adds jets:source_position, after the columns of the file
// and between two other added columns.
func sourcePositionCsvBuilder(format, compression, encoding string, shardOffset int) *ComputePipesContext {
	return ComputePipesContextTestBuilder{
		AddionalInputHeaders: []string{"added_before", SourcePositionColumn, "added_after"},
		Compression:          compression,
		CpipesMode:           "sharding",
		Delimiter:            ',',
		Encoding:             encoding,
		Format:               format,
		InputColumns:         []string{"id", "text", "added_before", SourcePositionColumn, "added_after"},
		ShardOffset:          shardOffset,
	}.build()
}

// readCsvSourcePositions reads every range of data with the csv reader and
// returns the records in order, each with its position.
func readCsvSourcePositions(t *testing.T, data []byte, ranges []FileKeyInfo, format, compression, encoding string,
	shardOffset int) []sourcePositionRead {
	t.Helper()
	var got []sourcePositionRead
	for _, info := range ranges {
		cpCtx := sourcePositionCsvBuilder(format, compression, encoding, shardOffset)
		ch := make(chan []any, 10000)
		_, _, err := cpCtx.ReadCsvFile(&FileName{InFileKeyInfo: info}, bytes.NewReader(rangeBytes(data, info)),
			nil, nil, ch, nil)
		close(ch)
		if err != nil {
			t.Fatalf("range %d to %d: %v", info.start, info.end, err)
		}
		for row := range ch {
			if len(row) != 5 || row[2] != nil || row[4] != nil {
				t.Fatalf("range %d to %d: record %v: want the two file columns, nil, the position, nil", info.start, info.end, row)
			}
			position, err := strconv.ParseInt(row[3].(string), 10, 64)
			if err != nil {
				t.Fatalf("range %d to %d: record %v: position: %v", info.start, info.end, row, err)
			}
			got = append(got, sourcePositionRead{fields: []string{textOf(row[0]), textOf(row[1])}, position: position})
		}
	}
	return got
}

// checkCsvPositionsResolve checks the records read are the records of the file,
// in order, each once, and that the csv record read from the file at its
// position is that record. data is the file as decoded (decompressed and
// decoded the same way); file is the file as stored (decompressed).
func checkCsvPositionsResolve(t *testing.T, what string, file []byte, decode func([]byte) []byte,
	want [][]string, got []sourcePositionRead) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: read %d records, want %d", what, len(got), len(want))
	}
	for i, r := range got {
		if strings.Join(r.fields, "|") != strings.Join(want[i], "|") {
			t.Fatalf("%s: record %d is %q, want %q", what, i, r.fields, want[i])
		}
		if i > 0 && r.position <= got[i-1].position {
			t.Fatalf("%s: record %d at %d, after record %d at %d", what, i, r.position, i-1, got[i-1].position)
		}
		if r.position < 0 || r.position >= int64(len(file)) {
			t.Fatalf("%s: record %d at %d, outside the file's %d bytes", what, i, r.position, len(file))
		}
		reader := csv.NewReader(bytes.NewReader(decode(file[r.position:])))
		reader.FieldsPerRecord = -1
		fields, err := reader.Read()
		if err != nil || strings.Join(fields, "|") != strings.Join(want[i], "|") {
			t.Fatalf("%s: record %d: the file read from its position %d gives %q (%v), want %q",
				what, i, r.position, fields, err, want[i])
		}
	}
}

// sourcePositionCsv is a csv file of n records, with a header, records of
// varying length, quoted fields holding the delimiter, a quoted field holding
// a line break (when multiLine), CRLF line ends, empty lines between records,
// and non-ASCII text. It returns the file and its records. A file cut into
// byte ranges has no quoted line break: a range is positioned after the last
// line break of its first shard_offset bytes, which may be inside a quoted
// field, so the sharding start's ranges hold no such record.
func sourcePositionCsv(n int, header, multiLine bool) (string, [][]string) {
	var b strings.Builder
	var records [][]string
	if header {
		b.WriteString("id,text\n")
	}
	for i := range n {
		id := strconv.Itoa(i)
		text := strings.Repeat("x", i%17)
		line := id + "," + text
		switch {
		case i%11 == 3:
			text = "a, b " + text
			line = id + `,"` + text + `"`
		case multiLine && i%13 == 5:
			text = "two\nlines" + text
			line = id + `,"` + text + `"`
		case i%7 == 2:
			text = "éàü" + text
			line = id + "," + text
		}
		records = append(records, []string{id, text})
		b.WriteString(line)
		switch {
		case i%5 == 1:
			b.WriteString("\r\n")
		case i%9 == 4:
			b.WriteString("\n\n")
		default:
			b.WriteString("\n")
		}
	}
	return b.String(), records
}

func identityDecode(b []byte) []byte { return b }

// textOf is a read value as text: an empty field is read as nil.
func textOf(v any) string {
	if v == nil {
		return ""
	}
	return v.(string)
}

func TestCsvSourcePositionsResolveToTheirRowsAcrossShards(t *testing.T) {
	for _, format := range []string{"csv", "headerless_csv"} {
		content, records := sourcePositionCsv(300, format == "csv", false)
		data := []byte(content)
		const shardOffset = 64
		for _, shardSize := range []int64{int64(len(data)) * 2, 1000, 257, 150} {
			ranges := shardRanges(t, int64(len(data)), shardSize, shardOffset)
			if shardSize < int64(len(data)) && len(ranges) < 3 {
				t.Fatalf("shard size %d: %d ranges, want several", shardSize, len(ranges))
			}
			what := fmt.Sprintf("%s, shard size %d (%d ranges)", format, shardSize, len(ranges))
			got := readCsvSourcePositions(t, data, ranges, format, "none", "", shardOffset)
			checkCsvPositionsResolve(t, what, data, identityDecode, records, got)
		}
		// Read whole, a record may hold a quoted line break: it starts on its first line
		content, records = sourcePositionCsv(300, format == "csv", true)
		data = []byte(content)
		whole := []FileKeyInfo{{key: "in/data.csv", size: len(data)}}
		got := readCsvSourcePositions(t, data, whole, format, "none", "", shardOffset)
		checkCsvPositionsResolve(t, format+", whole, with quoted line breaks", data, identityDecode, records, got)
	}
}

// The same file in UTF-8 and in ISO-8859-1: the position counts the file's
// bytes as stored, so a character stored as one byte and read as two moves no
// position. Invalid UTF-8, read as the replacement character, moves none either.
func TestCsvSourcePositionsCountTheBytesAsStored(t *testing.T) {
	content, records := sourcePositionCsv(200, true, false)
	latin1, err := encodeLatin1(content)
	if err != nil {
		t.Fatal(err)
	}
	invalid := strings.ReplaceAll(content, "é", "\xff")
	invalidRecords := make([][]string, len(records))
	for i, r := range records {
		invalidRecords[i] = []string{r[0], strings.ReplaceAll(r[1], "é", "�")}
	}
	decodeWith := func(encoding string) func([]byte) []byte {
		return func(b []byte) []byte {
			r, err := WrapReaderWithDecoder(bytes.NewReader(b), encoding)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			out.ReadFrom(r)
			return out.Bytes()
		}
	}
	for _, c := range []struct {
		encoding string
		data     []byte
		records  [][]string
	}{
		{"UTF-8", []byte(content), records},
		{"UTF-8", []byte(invalid), invalidRecords},
		{"ISO-8859-1", latin1, records},
	} {
		const shardOffset = 64
		for _, shardSize := range []int64{int64(len(c.data)) * 2, 300, 150} {
			ranges := shardRanges(t, int64(len(c.data)), shardSize, shardOffset)
			what := fmt.Sprintf("%s, shard size %d (%d ranges)", c.encoding, shardSize, len(ranges))
			got := readCsvSourcePositions(t, c.data, ranges, "csv", "none", c.encoding, shardOffset)
			checkCsvPositionsResolve(t, what, c.data, decodeWith(c.encoding), c.records, got)
		}
	}
}

func encodeLatin1(s string) ([]byte, error) {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 0xff {
			return nil, fmt.Errorf("rune %q is not latin-1", r)
		}
		out = append(out, byte(r))
	}
	return out, nil
}

// A gzip file is read whole, and its records' positions are in its
// decompressed content.
func TestCsvSourcePositionsOfAGzipFileAreInItsDecompressedContent(t *testing.T) {
	content, records := sourcePositionCsv(300, true, true)
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	gz.Write([]byte(content))
	gz.Close()
	info := FileKeyInfo{key: "in/data.csv.gz", size: compressed.Len()}
	got := readCsvSourcePositions(t, compressed.Bytes(), []FileKeyInfo{info}, "csv", "gzip", "", 64)
	checkCsvPositionsResolve(t, "gzip", []byte(content), identityDecode, records, got)
}

// A pipeline that does not name the column is read as before: no position, and
// the added columns are placeholders.
func TestCsvRecordsCarryNoSourcePositionUnlessAsked(t *testing.T) {
	content, records := sourcePositionCsv(50, true, true)
	cpCtx := ComputePipesContextTestBuilder{
		AddionalInputHeaders: []string{"added_before", "added_after"},
		Compression:          "none",
		CpipesMode:           "sharding",
		Delimiter:            ',',
		Format:               "csv",
		InputColumns:         []string{"id", "text", "added_before", "added_after"},
	}.build()
	ch := make(chan []any, 1000)
	_, _, err := cpCtx.ReadCsvFile(&FileName{InFileKeyInfo: FileKeyInfo{key: "in/data.csv", size: len(content)}},
		bytes.NewReader([]byte(content)), nil, nil, ch, nil)
	close(ch)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for row := range ch {
		if len(row) != 4 || row[0] != records[n][0] || row[2] != nil || row[3] != nil {
			t.Fatalf("record %d: %v", n, row)
		}
		n++
	}
	if n != len(records) {
		t.Fatalf("read %d records, want %d", n, len(records))
	}
}

// sourcePositionFixedWidth is a fixed-width file of n lines, a 4-character id
// then a 6-character text, with CRLF line ends on some lines and non-ASCII
// text on others.
func sourcePositionFixedWidth(n int) (string, [][]string) {
	var b strings.Builder
	var records [][]string
	for i := range n {
		id := fmt.Sprintf("%04d", i)
		text := fmt.Sprintf("t%05d", i)
		if i%7 == 2 {
			text = fmt.Sprintf("é%04d", i)
		}
		records = append(records, []string{id, text})
		b.WriteString(id + text)
		if i%5 == 1 {
			b.WriteString("\r\n")
		} else {
			b.WriteString("\n")
		}
	}
	return b.String(), records
}

func TestFixedWidthSourcePositionsResolveToTheirLinesAcrossShards(t *testing.T) {
	content, records := sourcePositionFixedWidth(300)
	latin1, err := encodeLatin1(content)
	if err != nil {
		t.Fatal(err)
	}
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	gz.Write([]byte(content))
	gz.Close()
	type fileCase struct {
		name, encoding, compression string
		data, stored                []byte // what is downloaded, and the file as stored (decompressed)
		textWidth                   int    // the text column's width in bytes, once decoded
	}
	for _, c := range []fileCase{
		{"uncompressed", "", "none", []byte(content), []byte(content), 6},
		{"ISO-8859-1", "ISO-8859-1", "none", latin1, latin1, 6},
		{"gzip", "", "gzip", compressed.Bytes(), []byte(content), 6},
	} {
		sp, err := buildFWSchemaProvider([]SchemaColumnSpec{{Name: "id", Length: 4}, {Name: "text", Length: c.textWidth}})
		if err != nil {
			t.Fatal(err)
		}
		const shardOffset = 32
		shardSizes := []int64{int64(len(c.data)) * 2}
		if c.compression == "none" {
			shardSizes = append(shardSizes, 500, 97)
		}
		for _, shardSize := range shardSizes {
			ranges := shardRanges(t, int64(len(c.data)), shardSize, shardOffset)
			what := fmt.Sprintf("%s, shard size %d (%d ranges)", c.name, shardSize, len(ranges))
			var got []sourcePositionRead
			for _, info := range ranges {
				cpCtx := ComputePipesContextTestBuilder{
					AddionalInputHeaders: []string{SourcePositionColumn, "added_after"},
					Compression:          c.compression,
					CpipesMode:           "sharding",
					Encoding:             c.encoding,
					Format:               "fixed_width",
					InputColumns:         []string{"id", "text", SourcePositionColumn, "added_after"},
					ShardOffset:          shardOffset,
				}.build()
				ch := make(chan []any, 10000)
				_, _, err := cpCtx.ReadFixedWidthFile(&FileName{InFileKeyInfo: info},
					bytes.NewReader(rangeBytes(c.data, info)), sp.FixedWidthEncodingInfo(), nil, nil, ch, nil)
				close(ch)
				if err != nil {
					t.Fatalf("%s: range %d to %d: %v", what, info.start, info.end, err)
				}
				for row := range ch {
					if len(row) != 4 || row[3] != nil {
						t.Fatalf("%s: record %v", what, row)
					}
					position, err := strconv.ParseInt(row[2].(string), 10, 64)
					if err != nil {
						t.Fatalf("%s: record %v: %v", what, row, err)
					}
					got = append(got, sourcePositionRead{fields: []string{textOf(row[0]), textOf(row[1])}, position: position})
				}
			}
			if len(got) != len(records) {
				t.Fatalf("%s: read %d records, want %d", what, len(got), len(records))
			}
			for i, r := range got {
				if r.fields[0] != records[i][0] || r.fields[1] != records[i][1] {
					t.Fatalf("%s: record %d is %q, want %q", what, i, r.fields, records[i])
				}
				// The line the file holds at the position, decoded, is the record's
				line, _, _ := bytes.Cut(c.stored[r.position:], []byte("\n"))
				decoded := string(bytes.TrimSuffix(line, []byte("\r")))
				if c.encoding == "ISO-8859-1" {
					runes := make([]rune, len(decoded))
					for j := range len(decoded) {
						runes[j] = rune(decoded[j])
					}
					decoded = string(runes)
				}
				if decoded != records[i][0]+records[i][1] {
					t.Fatalf("%s: record %d: the line at position %d is %q, want %q", what, i, r.position,
						decoded, records[i][0]+records[i][1])
				}
			}
		}
	}
}

// The document check refuses the column named twice, and a main input format
// or encoding that cannot give it; the start refuses the same of the format and
// encoding it resolves.
func TestSourcePositionIsRefusedWhereItCannotBeGiven(t *testing.T) {
	config := func(columns []string, format, encoding string) *ComputePipesConfig {
		return &ComputePipesConfig{
			Channels: []ChannelSpec{{Name: "input_row", Columns: columns}},
			PipesConfig: []PipeSpec{{InputChannel: InputChannelConfig{Name: "input_row", Type: "input",
				FileConfig: FileConfig{Format: format, Encoding: encoding}}}},
		}
	}
	for what, c := range map[string]struct {
		cpConfig *ComputePipesConfig
		refused  string
	}{
		"not asked":               {config([]string{"a"}, "parquet", "UTF-16"), ""},
		"asked of csv":            {config([]string{SourcePositionColumn}, "csv", "UTF-8"), ""},
		"asked, no format named":  {config([]string{SourcePositionColumn}, "", ""), ""},
		"asked of fixed_width":    {config([]string{"a", SourcePositionColumn}, "fixed_width", "ISO-8859-1"), ""},
		"named twice":             {config([]string{SourcePositionColumn, SourcePositionColumn}, "csv", ""), "2 times"},
		"asked of parquet":        {config([]string{SourcePositionColumn}, "parquet", ""), "is read as parquet"},
		"asked of xlsx":           {config([]string{SourcePositionColumn}, "xlsx", ""), "is read as xlsx"},
		"asked of a UTF-16 input": {config([]string{SourcePositionColumn}, "csv", "UTF-16LE"), "encoding UTF-16LE"},
	} {
		err := validateSourcePosition(c.cpConfig)
		switch {
		case c.refused == "" && err != nil:
			t.Errorf("%s: refused: %v", what, err)
		case c.refused != "" && (err == nil || !strings.Contains(err.Error(), c.refused) ||
			!strings.Contains(err.Error(), SourcePositionColumn)):
			t.Errorf("%s: got %v, want a refusal naming %s and %q", what, err, SourcePositionColumn, c.refused)
		}
	}
	asked := config([]string{SourcePositionColumn}, "", "")
	if err := checkSourcePositionInput(asked, "parquet", ""); err == nil || !strings.Contains(err.Error(), "parquet") {
		t.Errorf("the start reading parquet: got %v, want a refusal", err)
	}
	if err := checkSourcePositionInput(asked, "csv", "UTF-16BE"); err == nil {
		t.Errorf("the start reading UTF-16BE: got no refusal")
	}
	if err := checkSourcePositionInput(asked, "headerless_csv", "utf-8"); err != nil {
		t.Errorf("the start reading headerless_csv in utf-8: %v", err)
	}
	if err := checkSourcePositionInput(config([]string{"a"}, "", ""), "xlsx", ""); err != nil {
		t.Errorf("the start, not asked: %v", err)
	}
}

// The save check refuses what the start refuses.
func TestTheSaveRefusesASourcePositionTheStartRefuses(t *testing.T) {
	content := `{"cluster_config": {}, "channels": [{"name": "input_row", "columns": ["jets:source_position"]}],
	  "pipes_config": [{"type": "fan_out", "input_channel": {"type": "input", "name": "input_row", "format": "parquet"},
	  "apply": []}]}`
	findings := ValidateConfigDocument(content)
	found := false
	for _, f := range findings {
		if f.Code == "cpipes_config_source_position" {
			found = true
		}
	}
	if !found {
		t.Errorf("findings %v: want cpipes_config_source_position", findings)
	}
}
