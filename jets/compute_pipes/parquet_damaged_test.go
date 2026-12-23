package compute_pipes

// A parquet file damaged inside: its footer reads, so it opens. The library
// reports a page it cannot decode by a panic, and a page header it cannot read
// not at all: it drops the rest of the row group and ends in io.EOF.

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apache/arrow/go/v17/arrow"
	"github.com/apache/arrow/go/v17/arrow/array"
	"github.com/apache/arrow/go/v17/arrow/memory"
	"github.com/apache/arrow/go/v17/parquet"
	"github.com/apache/arrow/go/v17/parquet/compress"
	"github.com/apache/arrow/go/v17/parquet/file"
	"github.com/apache/arrow/go/v17/parquet/pqarrow"
)

const (
	damagedGroups    = 4
	damagedGroupRows = 1000
	damagedFileRows  = damagedGroups * damagedGroupRows
)

// parquetGroupsFile is a file of columns a and b, holding the same value in
// each row, in damagedGroups row groups.
func parquetGroupsFile(t *testing.T, codec compress.Compression) []byte {
	t.Helper()
	sc := arrow.NewSchema([]arrow.Field{
		{Name: "a", Type: arrow.BinaryTypes.String}, {Name: "b", Type: arrow.BinaryTypes.String}}, nil)
	var out bytes.Buffer
	w, err := pqarrow.NewFileWriter(sc, &out, parquet.NewWriterProperties(
		parquet.WithCompression(codec), parquet.WithDictionaryDefault(false)), pqarrow.DefaultWriterProps())
	if err != nil {
		t.Fatal(err)
	}
	for g := range damagedGroups {
		b := array.NewRecordBuilder(memory.DefaultAllocator, sc)
		for i := range damagedGroupRows {
			v := fmt.Sprintf("group %d row %d", g, i)
			b.Field(0).(*array.StringBuilder).Append(v)
			b.Field(1).(*array.StringBuilder).Append(v)
		}
		if err = w.Write(b.NewRecord()); err != nil {
			t.Fatal(err)
		}
		b.Release()
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// damageParquet overwrites, in row group 1 of each of columns, the data page's
// header, or a stretch in the middle of its data.
func damageParquet(t *testing.T, good []byte, header bool, columns ...int) []byte {
	t.Helper()
	r, err := file.NewParquetReader(bytes.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	bad := bytes.Clone(good)
	for _, c := range columns {
		chunk, err := r.MetaData().RowGroup(1).ColumnChunk(c)
		if err != nil {
			t.Fatal(err)
		}
		at := chunk.DataPageOffset()
		if header {
			for i := range int64(12) {
				bad[at+i] = 0xff
			}
			continue
		}
		at += chunk.TotalCompressedSize() / 2
		for i := range int64(40) {
			bad[at+i] ^= 0xff
		}
	}
	return bad
}

// readDamaged reads content as the main input's file, shard of shards, and
// returns the rows sent and the error, a panic's included, as LoadFiles' is.
func readDamaged(t *testing.T, content []byte, shard, shards int) (rows int, err error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.parquet")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	fh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	cpCtx := ComputePipesContextTestBuilder{CpipesMode: "reducing", Format: "parquet", InputColumns: []string{"a", "b"}}.build()
	ch := make(chan []any, damagedFileRows+1)
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("recovered: %v", r)
			}
		}()
		_, err = cpCtx.ReadParquetFileV2(&FileName{LocalFileName: path,
			InFileKeyInfo: FileKeyInfo{key: "main/in.parquet", start: shard, end: shards}}, fh, 1024, nil, nil, ch)
	}()
	return len(ch), err
}

func TestDamagedParquetMainInput(t *testing.T) {
	good := parquetGroupsFile(t, compress.Codecs.Snappy)
	const lost = "the parquet file 'main/in.parquet' is damaged: 3000 rows could be read and its footer counts 4000"

	if rows, err := readDamaged(t, good, 0, 1); err != nil || rows != damagedFileRows {
		t.Errorf("an intact file: %d rows, %v", rows, err)
	}
	for shard := range 2 {
		if rows, err := readDamaged(t, good, shard, 2); err != nil || rows != damagedFileRows/2 {
			t.Errorf("shard %d of an intact file: %d rows, %v", shard, rows, err)
		}
	}
	if _, err := readDamaged(t, damageParquet(t, good, true, 0, 1), 0, 1); err == nil || !strings.Contains(err.Error(), lost) {
		t.Errorf("a page header damaged in every column: %v, want %q", err, lost)
	}
	// The shards of a file: the one that reads to its end finds the rows missing
	if _, err := readDamaged(t, damageParquet(t, good, true, 0, 1), 1, 2); err == nil || !strings.Contains(err.Error(), lost) {
		t.Errorf("the last shard of the same file: %v, want %q", err, lost)
	}
	if _, err := readDamaged(t, damageParquet(t, good, true, 1), 0, 1); err == nil {
		t.Error("a page header damaged in one column of two was read without an error")
	}
	if _, err := readDamaged(t, damageParquet(t, good, false, 1), 0, 1); err == nil {
		t.Error("a page damaged was read without an error")
	}
}

// The merge is read as the upload reads it: through the pipe, from the
// goroutine that merges. A panic there that nothing recovers ends the test's
// process, as it ended the node's.
func TestDamagedParquetMerge(t *testing.T) {
	merge := func(files ...[]byte) ([]byte, error) {
		ch := make(chan FileName, len(files))
		for i, content := range files {
			path := filepath.Join(t.TempDir(), fmt.Sprintf("part%d", i))
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatal(err)
			}
			ch <- FileName{LocalFileName: path, InFileKeyInfo: FileKeyInfo{key: fmt.Sprintf("stage/part%d.parquet", i)}}
		}
		close(ch)
		return io.ReadAll(parquetMergeReader(0, nil, ch))
	}
	for name, codec := range map[string]compress.Compression{"snappy": compress.Codecs.Snappy, "zstd": compress.Codecs.Zstd} {
		t.Run(name, func(t *testing.T) {
			good := parquetGroupsFile(t, codec)
			out, err := merge(good, good, good)
			if err != nil {
				t.Fatalf("intact parts: %v", err)
			}
			r, err := file.NewParquetReader(bytes.NewReader(out))
			if err != nil {
				t.Fatalf("the merged file does not open: %v", err)
			}
			if n := r.NumRows(); n != 3*damagedFileRows {
				t.Errorf("intact parts: %d rows merged, want %d", n, 3*damagedFileRows)
			}
			for what, c := range map[string]struct {
				bad  []byte
				want string
			}{
				"a page header damaged in every column": {damageParquet(t, good, true, 0, 1), "3000 rows could be read and its footer counts 4000"},
				"a page header damaged in one column":   {damageParquet(t, good, true, 1), "mismatch number of rows"},
				"a page damaged":                        {damageParquet(t, good, false, 0), "recovered error"},
			} {
				_, err := merge(good, c.bad, good)
				if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "stage/part1.parquet") {
					t.Errorf("%s: %v, want %q naming stage/part1.parquet", what, err, c.want)
				}
			}
		})
	}
}
