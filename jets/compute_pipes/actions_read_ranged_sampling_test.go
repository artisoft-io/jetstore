package compute_pipes

import (
	"bytes"
	"fmt"
	"reflect"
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
