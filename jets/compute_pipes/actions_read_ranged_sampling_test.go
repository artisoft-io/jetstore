package compute_pipes

import (
	"bytes"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A byte range of a file (a shard of a large uncompressed file) is read with its
// last record dropped, the partial record at the range's end, which the next
// range reads whole. The csv and fixed-width readers keep the same sample of a
// range's rows as of the same rows read whole: the first row, then every
// sampling_rate-th row, the read ending once it holds sampling_max_count rows.
// Until 2026-11-29 a range kept a shifted sample: a row kept by the sampling
// check sent the row pending before it, so at sampling_rate 3 a range kept rows
// 0, 1, 4, 7 where a whole read keeps 0, 3, 6, 9.

const rangedSamplingRows = 13

// rangedSamplingWant is the sample of rows 0 to nRows-1: the first, then every
// rate-th, at most maxCount of them (0 for no limit).
func rangedSamplingWant(nRows, rate, maxCount int) []string {
	step := max(rate, 1)
	var want []string
	for i := 0; i < nRows; i += step {
		if maxCount > 0 && len(want) >= maxCount {
			break
		}
		want = append(want, fmt.Sprintf("%d", i))
	}
	return want
}

// rangedSamplingCase is one way to read the rows: whole, or as a byte range
// whose last record is partial, starting at the file's beginning or past it.
type rangedSamplingCase struct {
	name string
	data string
	info FileKeyInfo
	// shardOffset is the cluster's shard offset, for a range starting past the
	// file's beginning: the reader is given the bytes from start - shardOffset.
	shardOffset int
}

// rangedSamplingCases reads the same rows whole and as three ranges: from the
// file's start (header and all), and from past it (the shard offset bytes
// holding the end of the previous record), each ending in a partial record,
// either a full-width fragment or a short one.
func rangedSamplingCases(header, rows, previous, partial, shortPartial string) []rangedSamplingCase {
	whole := header + rows
	first := header + rows + partial
	// The shard offset bytes are the previous record's tail and its newline,
	// then the first bytes of this range's first record: the reader seeks back to
	// that newline and reads the record whole.
	head, _, _ := strings.Cut(rows, "\n")
	lead := head[:2]
	later := previous + rows + shortPartial
	return []rangedSamplingCase{
		{name: "whole", data: whole, info: FileKeyInfo{key: "in/part0001", size: len(whole)}},
		{name: "a range from the start", data: first,
			info: FileKeyInfo{key: "in/part0001", start: 0, end: len(first), size: len(first) + 100}},
		{name: "a range past the start", data: later, shardOffset: len(previous) + len(lead),
			info: FileKeyInfo{key: "in/part0001", start: 1000, end: 1000 + len(later), size: 5000}},
	}
}

func TestARangedCsvReadKeepsTheSampleOfAWholeRead(t *testing.T) {
	var rows strings.Builder
	for i := range rangedSamplingRows {
		fmt.Fprintf(&rows, "a,%d\n", i)
	}
	cases := rangedSamplingCases("name,row\n", rows.String(), "q,99\n", "z,9", "z")

	read := func(c rangedSamplingCase, rate, maxCount int) ([]string, error) {
		cpCtx := ComputePipesContextTestBuilder{
			Compression:      "none",
			CpipesMode:       "reducing",
			Delimiter:        ',',
			Format:           "csv",
			InputColumns:     []string{"name", "row"},
			SamplingRate:     rate,
			SamplingMaxCount: maxCount,
			ShardOffset:      c.shardOffset,
		}.build()
		ch := make(chan []any, 100)
		_, _, err := cpCtx.ReadCsvFile(&FileName{InFileKeyInfo: c.info}, bytes.NewReader([]byte(c.data)),
			nil, nil, ch, nil)
		close(ch)
		var kept []string
		for row := range ch {
			kept = append(kept, row[1].(string))
		}
		return kept, err
	}

	for _, rate := range []int{0, 1, 2, 3, 5} {
		for _, maxCount := range []int{0, 1, 2, 3, 5, 100} {
			want := rangedSamplingWant(rangedSamplingRows, rate, maxCount)
			for _, c := range cases {
				got, err := read(c, rate, maxCount)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("%s, sampling_rate %d, sampling_max_count %d: kept %v (%v), want %v",
						c.name, rate, maxCount, got, err, want)
				}
			}
		}
	}
}

func TestARangedFixedWidthReadKeepsTheSampleOfAWholeRead(t *testing.T) {
	var rows strings.Builder
	for i := range rangedSamplingRows {
		fmt.Fprintf(&rows, "a%03d\n", i)
	}
	cases := rangedSamplingCases("", rows.String(), "q099\n", "z099", "z0")
	sp, err := buildFWSchemaProvider([]SchemaColumnSpec{{Name: "name", Length: 1}, {Name: "row", Length: 3}})
	if err != nil {
		t.Fatal(err)
	}

	read := func(c rangedSamplingCase, rate, maxCount int) ([]string, error) {
		cpCtx := ComputePipesContextTestBuilder{
			Compression:      "none",
			CpipesMode:       "reducing",
			Format:           "fixed_width",
			InputColumns:     []string{"name", "row"},
			SamplingRate:     rate,
			SamplingMaxCount: maxCount,
			ShardOffset:      c.shardOffset,
		}.build()
		ch := make(chan []any, 100)
		_, _, err := cpCtx.ReadFixedWidthFile(&FileName{InFileKeyInfo: c.info}, bytes.NewReader([]byte(c.data)),
			sp.FixedWidthEncodingInfo(), nil, nil, ch, nil)
		close(ch)
		var kept []string
		for row := range ch {
			var n int
			fmt.Sscanf(row[1].(string), "%d", &n)
			kept = append(kept, fmt.Sprintf("%d", n))
		}
		return kept, err
	}

	for _, rate := range []int{0, 1, 2, 3, 5} {
		for _, maxCount := range []int{0, 1, 2, 3, 5, 100} {
			want := rangedSamplingWant(rangedSamplingRows, rate, maxCount)
			for _, c := range cases {
				got, err := read(c, rate, maxCount)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("%s, sampling_rate %d, sampling_max_count %d: kept %v (%v), want %v",
						c.name, rate, maxCount, got, err, want)
				}
			}
		}
	}
}

// A range reports and keeps what a whole read of the same rows does when rows
// are short or long: the same rows sent, the same bad rows reported, or the same
// error without a bad-rows channel. Until 2026-11-29, with
// variable_fields_per_record and the row length checks, a range reported an
// empty bad row for a short one, lost the row before it, and sent the short row
// as data.
var csvLineNumber = regexp.MustCompile(`on line \d+`)

func TestARangedCsvReadReportsTheBadRowsOfAWholeRead(t *testing.T) {
	const rows = "1,2\n3\n4,5\n6,7,8\n9,10\n11,12\n"
	type result struct {
		rows     [][]any
		badRows  []string
		count    int64
		badCount int64
		err      string
	}
	read := func(c rangedSamplingCase, variableFields, minLength, maxLength, withBadRows bool) result {
		cpCtx := ComputePipesContextTestBuilder{
			Compression:             "none",
			CpipesMode:              "sharding",
			Delimiter:               ',',
			EnforceRowMaxLength:     maxLength,
			EnforceRowMinLength:     minLength,
			Format:                  "headerless_csv",
			InputColumns:            []string{"c1", "c2"},
			ShardOffset:             c.shardOffset,
			VariableFieldsPerRecord: variableFields,
		}.build()
		ch := make(chan []any, 50)
		var badRowChannel *BadRowsChannel
		if withBadRows {
			badRowChannel = &BadRowsChannel{OutputCh: make(chan []byte, 50), doneCh: cpCtx.Done, errCh: cpCtx.ErrCh}
		}
		var r result
		var err error
		r.count, r.badCount, err = cpCtx.ReadCsvFile(&FileName{InFileKeyInfo: c.info}, bytes.NewReader([]byte(c.data)),
			nil, nil, ch, badRowChannel)
		if err != nil {
			// A range numbers the lines it reads from its own start
			r.err = csvLineNumber.ReplaceAllString(err.Error(), "on line N")
		}
		close(ch)
		for row := range ch {
			r.rows = append(r.rows, row)
		}
		if withBadRows {
			close(badRowChannel.OutputCh)
			for b := range badRowChannel.OutputCh {
				r.badRows = append(r.badRows, string(b))
			}
		}
		return r
	}

	for _, partial := range []string{"x,", "x", "x,y,z"} {
		cases := rangedSamplingCases("", rows, "q,99\n", partial, partial)
		for _, variableFields := range []bool{false, true} {
			for _, length := range [][2]bool{{false, false}, {true, false}, {false, true}, {true, true}} {
				for _, withBadRows := range []bool{true, false} {
					name := fmt.Sprintf("partial %q, variable_fields_per_record %v, enforce_row_min_length %v, "+
						"enforce_row_max_length %v, bad-rows channel %v", partial, variableFields, length[0], length[1], withBadRows)
					whole := read(cases[0], variableFields, length[0], length[1], withBadRows)
					for _, c := range cases[1:] {
						if got := read(c, variableFields, length[0], length[1], withBadRows); !reflect.DeepEqual(got, whole) {
							t.Errorf("%s, %s: got %+v, a whole read %+v", name, c.name, got, whole)
						}
					}
				}
			}
		}
	}

	// The case that showed it: with both length checks and a bad-rows channel,
	// the short and the long row are reported and every other row is kept.
	got := read(rangedSamplingCases("", rows, "q,99\n", "x,", "x")[1], true, true, true, true)
	want := result{rows: [][]any{{"1", "2"}, {"4", "5"}, {"9", "10"}, {"11", "12"}},
		badRows: []string{"3\n", "6,7,8\n"}, count: 4, badCount: 2}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("a range with a short and a long row: got %+v, want %+v", got, want)
	}
}

// The fixed-width reader adds the columns taken from the file's key
// (partfile_key_component) to each record before sending it, and a read that
// sends no record ends cleanly. Until 2026-11-29 it wrote them after its loop:
// into a record already sent, which its reader may be reading, or into no
// record at all, a panic, for an empty file or a range of one line.
func TestTheFixedWidthReaderAddsTheFileKeyColumnsToEachRecord(t *testing.T) {
	sp, err := buildFWSchemaProvider([]SchemaColumnSpec{{Name: "name", Length: 1}, {Name: "row", Length: 3}})
	if err != nil {
		t.Fatal(err)
	}
	read := func(data string, info FileKeyInfo) (rows [][]any, err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("panic: %v", r)
			}
		}()
		cpCtx := ComputePipesContextTestBuilder{
			Compression:  "none",
			CpipesMode:   "sharding",
			Format:       "fixed_width",
			InputColumns: []string{"name", "row", "part"},
			PartFileKeyComponents: []CompiledPartFileComponent{
				{ColumnName: "part", Regex: regexp.MustCompile(`part=(\w+)`)}},
		}.build()
		ch := make(chan []any)
		done := make(chan struct{})
		go func() {
			// Reads each record as it is sent, as a node's pipe does
			defer close(done)
			for row := range ch {
				rows = append(rows, slices.Clone(row))
			}
		}()
		_, _, err = cpCtx.ReadFixedWidthFile(&FileName{InFileKeyInfo: info}, bytes.NewReader([]byte(data)),
			sp.FixedWidthEncodingInfo(), nil, nil, ch, nil)
		close(ch)
		<-done
		return rows, err
	}
	const key = "in/part=p7/part0001"
	for _, c := range []struct {
		name string
		data string
		info FileKeyInfo
		want [][]any
	}{
		{"an empty file", "", FileKeyInfo{key: key}, nil},
		{"a range of one line", "a001\n", FileKeyInfo{key: key, end: 5, size: 50}, nil},
		{"a file of two lines", "a001\na002\n", FileKeyInfo{key: key, size: 10},
			[][]any{{"a", "001", "p7"}, {"a", "002", "p7"}}},
		{"a range of three lines", "a001\na002\na0", FileKeyInfo{key: key, end: 12, size: 50},
			[][]any{{"a", "001", "p7"}, {"a", "002", "p7"}}},
	} {
		rows, err := read(c.data, c.info)
		if err != nil || !reflect.DeepEqual(rows, c.want) {
			t.Errorf("%s: read %v, %v; want %v", c.name, rows, err, c.want)
		}
	}
}
