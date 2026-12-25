package compute_pipes

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/awsi"
)

// quotedLineBreakFile is a headerless csv whose record quotedRow holds a line
// break in its quoted first field, and the shard size that cuts the file just after
// that line break.
func quotedLineBreakFile(nRows, quotedRow int) (data []byte, shardSize int64) {
	var buf bytes.Buffer
	for i := range nRows {
		if i == quotedRow {
			fmt.Fprintf(&buf, "\"%d first line\n", i)
			shardSize = int64(buf.Len() + 2)
			buf.WriteString("second line\",y,z\n")
			continue
		}
		fmt.Fprintf(&buf, "%d,%s,z\n", i, strings.Repeat("x", i%17))
	}
	return buf.Bytes(), shardSize
}

// readRange reads one range of data as a node of the sharding step does.
func readRange(data []byte, info FileKeyInfo, set func(ic *InputChannelConfig)) (rows [][]any, err error) {
	cpCtx := ComputePipesContextTestBuilder{
		Compression: "none", CpipesMode: "sharding", Delimiter: ',', Format: "headerless_csv",
		InputColumns: []string{"id", "text", "z"}, ShardOffset: 64,
	}.build()
	if set != nil {
		set(&cpCtx.CpConfig.PipesConfig[0].InputChannel)
	}
	ch := make(chan []any, 1000)
	_, _, err = cpCtx.ReadCsvFile(&FileName{InFileKeyInfo: info}, bytes.NewReader(rangeBytes(data, info)),
		nil, nil, ch, nil)
	close(ch)
	for row := range ch {
		rows = append(rows, row)
	}
	return rows, err
}

// The error of a range read from inside a record names the likely cause and
// what to do, and keeps the parse error, whether the range is the file's last
// (two ranges) or not (more).
func TestAQuotedLineBreakNearACutIsNamedInTheError(t *testing.T) {
	for _, tc := range []struct{ nRows, quotedRow, minRanges, maxRanges int }{
		{100, 90, 2, 2},
		{300, 60, 3, 100},
	} {
		data, shardSize := quotedLineBreakFile(tc.nRows, tc.quotedRow)
		ranges := shardRanges(t, int64(len(data)), shardSize, 64)
		if len(ranges) < tc.minRanges || len(ranges) > tc.maxRanges {
			t.Fatalf("got %d ranges, want %d to %d", len(ranges), tc.minRanges, tc.maxRanges)
		}
		_, err := readRange(data, ranges[1], nil)
		if err == nil {
			t.Fatalf("%d ranges: the second is read from inside a record, with no error", len(ranges))
		}
		for _, want := range []string{`bare " in non-quoted-field`, "in/data.csv",
			fmt.Sprintf("starts at byte %d", ranges[1].start), "line breaks", "near the cut",
			"shard_offset", "default_shard_max_size_mb"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%d ranges: the error does not say %q: %v", len(ranges), want, err)
			}
		}
		// What the error says to do: with no shard_offset the file is read whole
		rows, _ := assignFileShards([]*awsi.S3Object{{Key: "in/data.csv", Size: int64(len(data))}},
			"headerless_csv", "none", shardSize, shardSize, 0, "s1", 0)
		if len(rows) != 1 {
			t.Fatalf("no shard_offset: got %d shards", len(rows))
		}
		records, err := readRange(data, FileKeyInfo{key: "in/data.csv", size: len(data)}, nil)
		if err != nil || len(records) != tc.nRows {
			t.Errorf("read whole: %d records, want %d, err %v", len(records), tc.nRows, err)
		}
	}
}

// A record that does not read is not laid to the cut when there is none before
// it, or no quoted field.
func TestTheCutIsNotNamedWhenItIsNotTheCause(t *testing.T) {
	bad := []byte("1,a\"b,z\n2,c,z\n")
	whole := FileKeyInfo{key: "in/data.csv", size: len(bad)}
	if _, err := readRange(bad, whole, nil); err == nil || strings.Contains(err.Error(), "cut") {
		t.Errorf("a file read whole: %v", err)
	}
	// A short row past the range's first record is the row's own fault
	long := []byte(strings.Repeat("1,a,z\n", 20) + "2,b\n" + strings.Repeat("3,c,z\n", 20))
	if _, err := readRange(long, FileKeyInfo{key: "in/data.csv", size: len(long), start: 30, end: len(long) - 1}, nil); err == nil ||
		!strings.Contains(err.Error(), "wrong number of fields") || strings.Contains(err.Error(), "cut") {
		t.Errorf("a short row in a range: %v", err)
	}
	past := &FileName{InFileKeyInfo: FileKeyInfo{key: "in/data.csv", size: 100, start: 10, end: 99}}
	for what, ic := range map[string]*InputChannelConfig{
		"no_quotes":               {FileConfig: FileConfig{NoQuotes: true}},
		"use_lazy_quotes_special": {FileConfig: FileConfig{UseLazyQuotesSpecial: true}},
	} {
		if hint := cutInsideRecordHint(past, ic, 64); hint != "" {
			t.Errorf("%s: %s", what, hint)
		}
	}
	if cutInsideRecordHint(past, &InputChannelConfig{}, 64) == "" {
		t.Error("a range past the file's start: no hint")
	}
}

// With use_lazy_quotes a cut near a quoted line break gives other records than
// the file's, with no error: what the start's warning is for.
func TestLazyQuotesReadsACutQuotedLineBreakWrongWithNoError(t *testing.T) {
	const nRows = 300
	data, shardSize := quotedLineBreakFile(nRows, 60)
	lazy := func(ic *InputChannelConfig) { ic.UseLazyQuotes = true }
	records, err := readRange(data, FileKeyInfo{key: "in/data.csv", size: len(data)}, lazy)
	if err != nil || len(records) != nRows {
		t.Fatalf("read whole: %d records, err %v", len(records), err)
	}
	ids := map[any]bool{}
	for _, info := range shardRanges(t, int64(len(data)), shardSize, 64) {
		rows, err := readRange(data, info, lazy)
		if err != nil {
			t.Fatalf("range %d to %d: %v", info.start, info.end, err)
		}
		for _, row := range rows {
			ids[row[0]] = true
		}
	}
	if ids["60 first line\nsecond line"] || !ids[`second line"`] {
		t.Error("the record with the quoted line break is read right: the warning is no longer needed")
	}
}

func TestTheStartWarnsOfLazyQuotesOnACutFile(t *testing.T) {
	channel := func(set func(ic *InputChannelConfig)) *InputChannelConfig {
		ic := &InputChannelConfig{Name: "input_row",
			FileConfig: FileConfig{Format: "csv", UseLazyQuotes: true}}
		if set != nil {
			set(ic)
		}
		return ic
	}
	files := func() []*awsi.S3Object {
		return []*awsi.S3Object{{Key: "in/small.csv", Size: 10}, {Key: "in/a.csv", Size: 1000}, {Key: "in/b.csv", Size: 1000}}
	}
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	for _, tc := range []struct {
		what        string
		ic          *InputChannelConfig
		compression string
		offset      int64
		warns       bool
	}{
		{"cut", channel(nil), "none", 16, true},
		{"cut, headerless_csv", channel(func(ic *InputChannelConfig) { ic.Format = "headerless_csv" }), "", 16, true},
		{"no shard_offset", channel(nil), "none", 0, false},
		{"compressed", channel(nil), "gzip", 16, false},
		{"default quoting", channel(func(ic *InputChannelConfig) { ic.UseLazyQuotes = false }), "none", 16, false},
		{"special", channel(func(ic *InputChannelConfig) { ic.UseLazyQuotesSpecial = true }), "none", 16, false},
		{"no quotes", channel(func(ic *InputChannelConfig) { ic.NoQuotes = true }), "none", 16, false},
		{"fixed_width", channel(func(ic *InputChannelConfig) { ic.Format = "fixed_width" }), "none", 16, false},
	} {
		out.Reset()
		rows, _ := assignFileShards(files(), tc.ic.Format, tc.compression, 300, 300, tc.offset, "s1", 0)
		warnLazyQuotesCut("session1", 0, tc.ic, rows)
		logged := out.String()
		if !tc.warns {
			if logged != "" {
				t.Errorf("%s: the start logs %q", tc.what, logged)
			}
			continue
		}
		for _, want := range []string{"session1 step 0: warning: ", "'input_row'", "use_lazy_quotes",
			"2 file(s)", "'in/a.csv'", "may give no error", "shard_offset"} {
			if !strings.Contains(logged, want) {
				t.Errorf("%s: the warning does not say %q: %q", tc.what, want, logged)
			}
		}
	}
	if !fileCalls(t, "actions_start_sharding_cp.go", "warnLazyQuotesCut") {
		t.Error("the sharding start does not call warnLazyQuotesCut")
	}
}
