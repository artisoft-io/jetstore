package compute_pipes

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/golang/snappy"
)

// A compressed file is never cut into byte ranges: a range of a compressed
// stream is not a stream, and the shard offset that finds a range's first row is
// applied to uncompressed files only. So the sharding start assigns a compressed
// file to one shard, downloaded whole, whatever its size, and the csv reader
// refuses a byte range of one, naming the file, rather than read a fragment.
// Until 2026-11-29 a compressed csv larger than the shard's maximum size was cut
// as an uncompressed one is, and each node decompressed its fragment as is.

func TestACompressedFileIsAssignedToOneShard(t *testing.T) {
	objects := func() []*awsi.S3Object { return []*awsi.S3Object{{Key: "in/f1", Size: 100}} }
	for _, c := range []struct {
		format, compression string
		wantShards          int
	}{
		{"csv", "snappy", 1},
		{"headerless_csv", "snappy", 1},
		{"fixed_width", "snappy", 1},
		{"csv", "none", 3},
		{"csv", "", 3},
		// a parquet file's shards are shares of its rows, each downloaded whole
		{"parquet", "snappy", 3},
	} {
		rows, nShards := assignFileShards(objects(), c.format, c.compression, 40, 50, 5, "s", 0)
		if nShards != c.wantShards || len(rows) != c.wantShards {
			t.Errorf("%s, compression %q: %d shards in %d rows, want %d", c.format, c.compression, nShards, len(rows), c.wantShards)
			continue
		}
		if c.wantShards == 1 && !reflect.DeepEqual(rows[0][3:5], []any{int64(0), int64(0)}) {
			t.Errorf("%s, compression %q: shard %v, want the whole file (0, 0)", c.format, c.compression, rows[0][3:5])
		}
	}
}

// The compression the sharding start decides on is the channel's as the node
// reads it: the input channel's, else its schema provider's, else a stage
// channel's default, snappy.
func TestTheShardingStartReadsTheChannelsCompression(t *testing.T) {
	for _, c := range []struct {
		ic   InputChannelConfig
		sp   SchemaProviderSpec
		want string
	}{
		{InputChannelConfig{Type: "input", Compression: "snappy"}, SchemaProviderSpec{Compression: "none"}, "snappy"},
		{InputChannelConfig{Type: "input"}, SchemaProviderSpec{Compression: "snappy"}, "snappy"},
		{InputChannelConfig{Type: "input"}, SchemaProviderSpec{}, "none"},
		{InputChannelConfig{Type: "stage"}, SchemaProviderSpec{}, "snappy"},
		{InputChannelConfig{Type: "stage", Compression: "none"}, SchemaProviderSpec{}, "none"},
	} {
		if got := shardingCompressionOf(&c.ic, &c.sp); got != c.want {
			t.Errorf("%s channel compression %q, schema provider's %q: %q, want %q",
				c.ic.Type, c.ic.Compression, c.sp.Compression, got, c.want)
		}
	}
}

func TestTheCsvReaderRefusesAByteRangeOfACompressedFile(t *testing.T) {
	var buf bytes.Buffer
	w := snappy.NewBufferedWriter(&buf)
	if _, err := w.Write([]byte("name,row\na,1\nb,2\n")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "part0001")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	read := func(info FileKeyInfo) ([][]any, error) {
		cpCtx := mergeTestContext([]string{"name", "row"})
		cpCtx.CpConfig.PipesConfig[0].InputChannel.Compression = "snappy"
		fh, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer fh.Close()
		ch := make(chan []any, 10)
		_, _, err = cpCtx.ReadCsvFile(&FileName{LocalFileName: path, InFileKeyInfo: info}, fh, nil, nil, ch, nil)
		close(ch)
		var rows [][]any
		for row := range ch {
			rows = append(rows, row)
		}
		return rows, err
	}
	// The whole file reads.
	rows, err := read(FileKeyInfo{key: "in/part0001", size: buf.Len()})
	if err != nil || len(rows) != 2 {
		t.Fatalf("the whole file: %d rows, %v; want 2 rows", len(rows), err)
	}
	// A byte range of it is refused, naming the file.
	for _, info := range []FileKeyInfo{
		{key: "in/part0001", size: buf.Len(), start: 0, end: 10},
		{key: "in/part0001", size: buf.Len(), start: 6, end: buf.Len() - 1},
	} {
		rows, err = read(info)
		if err == nil || !strings.Contains(err.Error(), "in/part0001") || len(rows) != 0 {
			t.Errorf("bytes %d-%d: %d rows, %v; want the refusal naming the file and no row", info.start, info.end, len(rows), err)
		}
	}
}
