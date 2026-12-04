package compute_pipes

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/awsi"
)

// A file the sharding start cuts into byte ranges is read whole across its
// ranges: every record once, the file's last record included. The last range
// ends at the file's last byte, size-1 (the range is inclusive), and until
// 2026-12-03 the csv and fixed-width readers took a range ending before size
// to end before the file's end, and dropped the file's last record as the
// partial record of a range.

// shardRanges is how the sharding start cuts a file of size bytes into byte
// ranges of about shardSize bytes (assignShardInfo), each from start to end
// (inclusive), the ranges past the first starting offset bytes early. One
// range, the whole file, when it is not cut.
func shardRanges(t *testing.T, size, shardSize, offset int64) []FileKeyInfo {
	t.Helper()
	rows, _ := assignShardInfo([]*awsi.S3Object{{Key: "in/data.csv", Size: size}},
		shardSize, shardSize, offset, true, "s1", 0)
	ranges := make([]FileKeyInfo, 0, len(rows))
	for _, row := range rows {
		ranges = append(ranges, FileKeyInfo{key: "in/data.csv", size: int(size),
			start: int(row[3].(int64)), end: int(row[4].(int64))})
	}
	return ranges
}

// rangeBytes is what a node downloads for a range: the bytes from start to
// end, inclusive, or the whole file when the range is not cut.
func rangeBytes(data []byte, info FileKeyInfo) []byte {
	if info.end <= 0 {
		return data
	}
	return data[info.start : info.end+1]
}

func TestASplitFileIsReadWholeAcrossItsRanges(t *testing.T) {
	const nRows = 300
	var csvData, fwData strings.Builder
	for i := range nRows {
		fmt.Fprintf(&csvData, "%d,%s\n", i, strings.Repeat("x", i%17))
		fmt.Fprintf(&fwData, "%04d%s\n", i, strings.Repeat("y", 6))
	}
	sp, err := buildFWSchemaProvider([]SchemaColumnSpec{{Name: "id", Length: 4}, {Name: "text", Length: 6}})
	if err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"headerless_csv", "fixed_width"} {
		data := []byte(csvData.String())
		if format == "fixed_width" {
			data = []byte(fwData.String())
		}
		for _, withoutLastEol := range []bool{false, true} {
			file := data
			if withoutLastEol {
				file = bytes.TrimSuffix(data, []byte("\n"))
			}
			for _, shardSize := range []int64{1000, 333} {
				ranges := shardRanges(t, int64(len(file)), shardSize, 64)
				var ids []string
				for _, info := range ranges {
					cpCtx := ComputePipesContextTestBuilder{
						Compression:  "none",
						CpipesMode:   "sharding",
						Delimiter:    ',',
						Format:       format,
						InputColumns: []string{"id", "text"},
						ShardOffset:  64,
					}.build()
					ch := make(chan []any, 1000)
					if format == "fixed_width" {
						_, _, err = cpCtx.ReadFixedWidthFile(&FileName{InFileKeyInfo: info},
							bytes.NewReader(rangeBytes(file, info)), sp.FixedWidthEncodingInfo(), nil, nil, ch, nil)
					} else {
						_, _, err = cpCtx.ReadCsvFile(&FileName{InFileKeyInfo: info},
							bytes.NewReader(rangeBytes(file, info)), nil, nil, ch, nil)
					}
					close(ch)
					if err != nil {
						t.Fatalf("%s, range %d to %d: %v", format, info.start, info.end, err)
					}
					for row := range ch {
						ids = append(ids, row[0].(string))
					}
				}
				what := fmt.Sprintf("%s, shard size %d (%d ranges), last end-of-line %v", format, shardSize,
					len(ranges), !withoutLastEol)
				if len(ranges) < 3 {
					t.Fatalf("%s: want several ranges", what)
				}
				if len(ids) != nRows {
					t.Fatalf("%s: read %d records, want %d", what, len(ids), nRows)
				}
				for i, id := range ids {
					want := fmt.Sprintf("%d", i)
					if format == "fixed_width" {
						want = fmt.Sprintf("%04d", i)
					}
					if id != want {
						t.Fatalf("%s: record %d is %s, want %s", what, i, id, want)
					}
				}
			}
		}
	}
}
