package compute_pipes

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/awsi"
)

func TestAssignShardInfo10(t *testing.T) {

	// func assignShardInfo(s3Objects []*awsi.S3Object, shardSize, maxShardSize int64,
	// 	doSplitFiles bool, sessionId string) ([][]any, int) {

	rows, nShards := assignShardInfo(
		[]*awsi.S3Object{
			{Key: "file_key1", Size: 100},
		}, 20, 35, 0, true, "012345", 0)

	if len(rows) != 5 {
		t.Errorf("Expecting 5 row, got %d", len(rows))
	}
	if nShards != 5 {
		t.Errorf("error, expecting 5 shard, got %d", nShards)
	}
	// The last chunk ends at the file's last byte, Size-1: the range is inclusive.
	expected := [][]any{
		{"012345", "file_key1", int64(100), int64(0), int64(20), 0, 0},
		{"012345", "file_key1", int64(100), int64(21), int64(41), 1, 0},
		{"012345", "file_key1", int64(100), int64(42), int64(62), 2, 0},
		{"012345", "file_key1", int64(100), int64(63), int64(83), 3, 0},
		{"012345", "file_key1", int64(100), int64(84), int64(99), 4, 0},
	}

	for i, row := range rows {
		fmt.Printf("Got row[%d]: %v\n", i, row)
		for j, elm := range row {
			if expected[i][j] != elm {
				t.Errorf("error at (%d, %d), expecting %v got %v", i, j, expected[i][j], elm)
			}
		}
	}
}

func TestAssignShardInfoP10(t *testing.T) {

	rows, nShards := assignShardInfoParquet(
		[]*awsi.S3Object{
			{Key: "file_key1", Size: 25},
		}, 20, 35, true, "012345", 0)

	if len(rows) != 1 {
		t.Errorf("Expecting 1 row, got %d", len(rows))
	}
	if nShards != 1 {
		t.Errorf("error, expecting 1 shard, got %d", nShards)
	}
	expected := [][]any{
		{"012345", "file_key1", int64(25), int64(0), int64(0), 0, 0},
	}

	for i, row := range rows {
		fmt.Printf("Got row[%d]: %v\n", i, row)
		for j, elm := range row {
			if expected[i][j] != elm {
				t.Errorf("error at (%d, %d), expecting %v got %v", i, j, expected[i][j], elm)
			}
		}
	}
}

func TestAssignShardInfoP11(t *testing.T) {

	rows, nShards := assignShardInfoParquet(
		[]*awsi.S3Object{
			{Key: "file_key1", Size: 100},
		}, 75, 85, true, "012345", 0)

	if len(rows) != 2 {
		t.Errorf("Expecting 2 rows, got %d", len(rows))
	}
	if nShards != 2 {
		t.Errorf("error, expecting 2 shards, got %d", nShards)
	}
	expected := [][]any{
		{"012345", "file_key1", int64(100), int64(0), int64(2), 0, 0},
		{"012345", "file_key1", int64(100), int64(1), int64(2), 1, 0},
	}

	for i, row := range rows {
		fmt.Printf("Got row[%d]: %v\n", i, row)
		for j, elm := range row {
			if expected[i][j] != elm {
				t.Errorf("error at (%d, %d), expecting %v got %v", i, j, expected[i][j], elm)
			}
		}
	}
}

func TestAssignShardInfoP12(t *testing.T) {

	rows, nShards := assignShardInfoParquet(
		[]*awsi.S3Object{
			{Key: "file_key1", Size: 100},
		}, 20, 35, true, "012345", 0)

	if len(rows) != 5 {
		t.Errorf("Expecting 5 row, got %d", len(rows))
	}
	if nShards != 5 {
		t.Errorf("error, expecting 5 shard, got %d", nShards)
	}
	expected := [][]any{
		{"012345", "file_key1", int64(100), int64(0), int64(5), 0, 0},
		{"012345", "file_key1", int64(100), int64(1), int64(5), 1, 0},
		{"012345", "file_key1", int64(100), int64(2), int64(5), 2, 0},
		{"012345", "file_key1", int64(100), int64(3), int64(5), 3, 0},
		{"012345", "file_key1", int64(100), int64(4), int64(5), 4, 0},
	}

	for i, row := range rows {
		fmt.Printf("Got row[%d]: %v\n", i, row)
		for j, elm := range row {
			if expected[i][j] != elm {
				t.Errorf("error at (%d, %d), expecting %v got %v", i, j, expected[i][j], elm)
			}
		}
	}
}

func TestAssignShardInfoP13(t *testing.T) {

	rows, nShards := assignShardInfoParquet(
		[]*awsi.S3Object{
			{Key: "file_key40", Size: 40},
			{Key: "file_key10", Size: 10},
			{Key: "file_key30", Size: 30},
			{Key: "file_key11", Size: 11},
		}, 20, 35, true, "012345", 0)

	if len(rows) != 5 {
		t.Errorf("Expecting 5 row, got %d", len(rows))
	}
	if nShards != 4 {
		t.Errorf("error, expecting 4 shard, got %d", nShards)
	}
	expected := [][]any{
		{"012345", "file_key10", int64(10), int64(0), int64(0), 0, 0},
		{"012345", "file_key11", int64(11), int64(0), int64(0), 0, 0},
		{"012345", "file_key30", int64(30), int64(0), int64(0), 1, 0},
		{"012345", "file_key40", int64(40), int64(0), int64(2), 2, 0},
		{"012345", "file_key40", int64(40), int64(1), int64(2), 3, 0},
	}

	for i, row := range rows {
		fmt.Printf("Got row[%d]: %v\n", i, row)
		for j, elm := range row {
			if expected[i][j] != elm {
				t.Errorf("error at (%d, %d), expecting %v got %v", i, j, expected[i][j], elm)
			}
		}
	}
}

func TestAssignShardInfo11(t *testing.T) {
	// shard_offset = 10
	rows, nShards := assignShardInfo(
		[]*awsi.S3Object{
			{Key: "file_key1", Size: 100},
		}, 20, 35, 10, true, "012345", 0)

	if len(rows) != 5 {
		t.Errorf("Expecting 5 row, got %d", len(rows))
	}
	if nShards != 5 {
		t.Errorf("error, expecting 5 shard, got %d", nShards)
	}
	expected := [][]any{
		{"012345", "file_key1", int64(100), int64(0), int64(20), 0, 0},
		{"012345", "file_key1", int64(100), int64(11), int64(41), 1, 0},
		{"012345", "file_key1", int64(100), int64(32), int64(62), 2, 0},
		{"012345", "file_key1", int64(100), int64(53), int64(83), 3, 0},
		{"012345", "file_key1", int64(100), int64(74), int64(99), 4, 0},
	}

	for i, row := range rows {
		fmt.Printf("Got row[%d]: %v\n", i, row)
		for j, elm := range row {
			if expected[i][j] != elm {
				t.Errorf("error at (%d, %d), expecting %v got %v", i, j, expected[i][j], elm)
			}
		}
	}
}

func TestAssignShardInfo2(t *testing.T) {

	// func assignShardInfo(s3Objects []*awsi.S3Object, shardSize, maxShardSize int64,
	// 	doSplitFiles bool, sessionId string) ([][]any, int) {

	rows, nShards := assignShardInfo(
		[]*awsi.S3Object{
			{Key: "file_key1", Size: 20},
			{Key: "file_key2", Size: 20},
			{Key: "file_key3", Size: 20},
		}, 100, 135, 10, true, "012345", 0)

	if len(rows) != 3 {
		t.Errorf("Expecting 3 row, got %d", len(rows))
	}
	if nShards != 1 {
		t.Errorf("error, expecting 1 shard, got %d", nShards)
	}
	expected := [][]any{
		{"012345", "file_key1", int64(20), int64(0), int64(0), 0, 0},
		{"012345", "file_key2", int64(20), int64(0), int64(0), 0, 0},
		{"012345", "file_key3", int64(20), int64(0), int64(0), 0, 0},
	}

	for i, row := range rows {
		fmt.Printf("Got row[%d]: %v\n", i, row)
		for j, elm := range row {
			if expected[i][j] != elm {
				t.Errorf("error at (%d, %d), expecting %v got %v", i, j, expected[i][j], elm)
			}
		}
	}
}

func TestAssignShardInfo3(t *testing.T) {

	// func assignShardInfo(s3Objects []*awsi.S3Object, shardSize, maxShardSize int64,
	// 	doSplitFiles bool, sessionId string) ([][]any, int) {

	rows, nShards := assignShardInfo(
		[]*awsi.S3Object{
			{Key: "file_key1", Size: 10},
			{Key: "file_key2", Size: 20},
			{Key: "file_key3", Size: 20},
		}, 20, 35, 0, true, "012345", 0)

	if len(rows) != 3 {
		t.Errorf("Expecting 3 row, got %d", len(rows))
	}
	if nShards != 2 {
		t.Errorf("error, expecting 2 shard, got %d", nShards)
	}
	expected := [][]any{
		{"012345", "file_key1", int64(10), int64(0), int64(0), 0, 0},
		{"012345", "file_key2", int64(20), int64(0), int64(0), 0, 0},
		{"012345", "file_key3", int64(20), int64(0), int64(0), 1, 0},
	}

	for i, row := range rows {
		fmt.Printf("Got row[%d]: %v\n", i, row)
		for j, elm := range row {
			if expected[i][j] != elm {
				t.Errorf("error at (%d, %d), expecting %v got %v", i, j, expected[i][j], elm)
			}
		}
	}
}

func TestAssignShardInfo4(t *testing.T) {

	// func assignShardInfo(s3Objects []*awsi.S3Object, shardSize, maxShardSize int64,
	// 	doSplitFiles bool, sessionId string) ([][]any, int) {

	rows, nShards := assignShardInfo(
		[]*awsi.S3Object{
			{Key: "file_key1", Size: 10},
			{Key: "file_key2", Size: 50},
			{Key: "file_key3", Size: 20},
		}, 20, 35, 0, true, "012345", 0)

	if len(rows) != 5 {
		t.Errorf("Expecting 5 row, got %d", len(rows))
	}
	if nShards != 4 {
		t.Errorf("error, expecting 4 shard, got %d", nShards)
	}
	expected := [][]any{
		{"012345", "file_key1", int64(10), int64(0), int64(0), 0, 0},
		{"012345", "file_key2", int64(50), int64(0), int64(10), 0, 0},
		{"012345", "file_key2", int64(50), int64(11), int64(31), 1, 0},
		{"012345", "file_key2", int64(50), int64(32), int64(49), 2, 0},
		{"012345", "file_key3", int64(20), int64(0), int64(0), 3, 0},
	}

	for i, row := range rows {
		fmt.Printf("Got row[%d]: %v\n", i, row)
		for j, elm := range row {
			if expected[i][j] != elm {
				t.Errorf("error at (%d, %d), expecting %v got %v", i, j, expected[i][j], elm)
			}
		}
	}
}

// keysOf returns the object keys of s3Objects, for comparing prune results.
func keysOf(s3Objects []*awsi.S3Object) []string {
	keys := make([]string, 0, len(s3Objects))
	for _, obj := range s3Objects {
		keys = append(keys, obj.Key)
	}
	return keys
}

func TestPruneIgnoredFileKeys(t *testing.T) {

	// func pruneIgnoredFileKeys(s3Objects []*awsi.S3Object, ignore string) []*awsi.S3Object

	sentinel := "client/period/_COMPLETE"
	property := "client/period/run_properties.txt"
	part1 := "client/period/claims_part1.csv"
	part2 := "client/period/claims_part2.csv"

	folder := []*awsi.S3Object{
		{Key: sentinel, Size: 0},
		{Key: property, Size: 120},
		{Key: part1, Size: 4000},
		{Key: part2, Size: 5000},
	}

	tests := []struct {
		name     string
		ignore   string
		wantKeys []string
	}{
		{
			name:     "absent, ie the zero value of an env var that is not set",
			ignore:   "",
			wantKeys: []string{sentinel, property, part1, part2},
		},
		{
			name:     "one entry, the case this was built for",
			ignore:   "run_properties.txt",
			wantKeys: []string{sentinel, part1, part2},
		},
		{
			name:     "several entries",
			ignore:   "run_properties.txt|_COMPLETE|claims_part2.csv",
			wantKeys: []string{part1},
		},
		{
			name:     "an entry matching nothing",
			ignore:   "no_such_file.txt",
			wantKeys: []string{sentinel, property, part1, part2},
		},
		{
			name:     "entries matching every object",
			ignore:   "_COMPLETE|run_properties.txt|claims_part1.csv|claims_part2.csv",
			wantKeys: []string{},
		},
		{
			name:     "a folder prefix matches nothing: the match is a suffix, not a prefix",
			ignore:   "client/period/",
			wantKeys: []string{sentinel, property, part1, part2},
		},
		{
			name:     "a path-bearing entry, matched against the whole key",
			ignore:   "period/run_properties.txt",
			wantKeys: []string{sentinel, part1, part2},
		},
		{
			name:     "a path-bearing entry whose path does not match prunes nothing",
			ignore:   "other/run_properties.txt",
			wantKeys: []string{sentinel, property, part1, part2},
		},
		{
			name:     "an empty entry prunes nothing, it does not match every key",
			ignore:   "run_properties.txt||",
			wantKeys: []string{sentinel, part1, part2},
		},
		{
			name:     "only empty entries, same as absent",
			ignore:   "|",
			wantKeys: []string{sentinel, property, part1, part2},
		},
		{
			name:     "entries padded with whitespace are trimmed, not matched as written",
			ignore:   " run_properties.txt | _COMPLETE\t",
			wantKeys: []string{part1, part2},
		},
		{
			name:     "a whitespace-only entry is empty, it does not match keys ending in a space",
			ignore:   "run_properties.txt|  ",
			wantKeys: []string{sentinel, part1, part2},
		},
		{
			name:     "a whitespace-only value is the same as absent",
			ignore:   " \t ",
			wantKeys: []string{sentinel, property, part1, part2},
		},
		{
			name:     "the suffix carries no path boundary, so .csv prunes every data file",
			ignore:   ".csv",
			wantKeys: []string{sentinel, property},
		},
	}

	for _, test := range tests {
		got := keysOf(pruneIgnoredFileKeys(folder, test.ignore))
		if !slices.Equal(got, test.wantKeys) {
			t.Errorf("%s: with ignore %q, expecting %v, got %v", test.name, test.ignore,
				test.wantKeys, got)
		}
	}

	// A nil slice is not a special case
	if got := pruneIgnoredFileKeys(nil, "run_properties.txt"); len(got) != 0 {
		t.Errorf("error: expecting an empty result for a nil input, got %v", keysOf(got))
	}
}

// TestPruneIgnoredFileKeysEmptyFolder covers pruning that empties the input folder.
// ShardFileKeys calls S3 (awsi.ListS3Objects) and has no unit test, so this
// asserts the helper's output against the two guards that reach
// "error: input folder contains no data files" rather than calling ShardFileKeys: the
// len(s3Objects) == 0 guard after the listing, and the TotalFileSize == 0 guard after
// the sizes are summed, which is the one a folder still holding the 0-byte sentinel reaches.
func TestPruneIgnoredFileKeysEmptyFolder(t *testing.T) {

	// Everything pruned: len(s3Objects) is 0, which is the len(s3Objects) == 0 guard
	folder := []*awsi.S3Object{
		{Key: "client/period/run_properties.txt", Size: 120},
	}
	pruned := pruneIgnoredFileKeys(folder, "run_properties.txt")
	if len(pruned) != 0 {
		t.Errorf("error: expecting an empty folder, so that the len(s3Objects) == 0 guard is reached, got %v",
			keysOf(pruned))
	}

	// The sentinel survives the prune, being neither the ignored name nor a suffix of it,
	// so the len(s3Objects) == 0 guard is not reached and the TotalFileSize == 0 one is:
	// the sum of the sizes is 0 because the sentinel is a 0-byte file.
	folder = []*awsi.S3Object{
		{Key: "client/period/_COMPLETE", Size: 0},
		{Key: "client/period/run_properties.txt", Size: 120},
	}
	pruned = pruneIgnoredFileKeys(folder, "run_properties.txt")
	if len(pruned) != 1 {
		t.Errorf("error: expecting the sentinel to survive the prune, got %v", keysOf(pruned))
	}
	var totalFileSize int64
	for _, obj := range pruned {
		totalFileSize += obj.Size
	}
	if totalFileSize != 0 {
		t.Errorf("error: expecting a total file size of 0, so that the TotalFileSize == 0 guard is reached, got %d",
			totalFileSize)
	}
}

// TestPruneIgnoredFileKeysLogsSkippedEntries asserts that an entry skipped for being
// empty, after trimming, is logged, so that a stray '|' or a blank entry in
// ${JETS_IGNORE_FILE} is visible in the run's log rather than silent.
func TestPruneIgnoredFileKeysLogsSkippedEntries(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	folder := []*awsi.S3Object{{Key: "client/period/run_properties.txt", Size: 120}}
	pruneIgnoredFileKeys(folder, "run_properties.txt| |")
	out := buf.String()
	for _, want := range []string{"Skipping empty entry 2 of ${JETS_IGNORE_FILE}",
		"Skipping empty entry 3 of ${JETS_IGNORE_FILE}"} {
		if !strings.Contains(out, want) {
			t.Errorf("expecting the log to contain %q, got %q", want, out)
		}
	}
	if strings.Contains(out, "Skipping empty entry 1 ") {
		t.Errorf("entry 1 is not empty and must not be reported as skipped, got %q", out)
	}
}

// A merge channel's files are assigned to shards by the merge channel's own
// format, as a main input of that format would be, whatever the main input's
// format. A merge channel reads csv or headerless_csv, so with a shard_offset a
// file larger than the shard's maximum is split into byte ranges, which the
// download and the csv reader read as such. Until 2026-11-29 they were assigned
// by the main input's format: beside a parquet main input a merge channel's file
// got shares of its rows (0 to 4 of 5), which the download read as the byte
// ranges 0-5, 1-5 and so on, and the csv reader read almost nothing of the file.
func TestAMergeChannelIsShardedByItsOwnFormat(t *testing.T) {
	mergeObjects := func() [][]*awsi.S3Object {
		return [][]*awsi.S3Object{{{Key: "stage/merge/part0001", Size: 100}}}
	}
	// The byte ranges of a 100-byte csv file in shards of 20 to 35 bytes, each
	// range after the first starting shard_offset (5) bytes early.
	want := [][]any{
		{"012345", "stage/merge/part0001", int64(100), int64(0), int64(20), 0, 1},
		{"012345", "stage/merge/part0001", int64(100), int64(16), int64(41), 1, 1},
		{"012345", "stage/merge/part0001", int64(100), int64(37), int64(62), 2, 1},
		{"012345", "stage/merge/part0001", int64(100), int64(58), int64(83), 3, 1},
		{"012345", "stage/merge/part0001", int64(100), int64(79), int64(99), 4, 1},
	}
	// The merge channel's own format, csv, headerless_csv, or none (the stage
	// default, headerless_csv): the main input's is not an input of the
	// assignment.
	for _, mergeFormat := range []string{"csv", "headerless_csv", ""} {
		got := assignMergeChannelShards(mergeObjects(),
			[]InputChannelConfig{{Name: "merge_in", FileConfig: FileConfig{Format: mergeFormat}}},
			20, 35, 5, "012345")
		if !reflect.DeepEqual(got, want) {
			t.Errorf("a %q merge channel: shards %v, want %v", mergeFormat, got, want)
		}
	}
}

// The main input's files are assigned as before: a parquet file's shards are
// shares of its rows, a csv or fixed-width file's are byte ranges, and without a
// shard_offset no file is split.
func TestTheMainInputIsShardedByItsFormat(t *testing.T) {
	objects := func() []*awsi.S3Object { return []*awsi.S3Object{{Key: "in/f1", Size: 100}} }
	for _, c := range []struct {
		format     string
		offset     int64
		wantShards int
		wantSecond []any // shard_start and shard_end of the second row, nil for one row
	}{
		{"parquet", 5, 3, []any{int64(1), int64(3)}},
		{"parquet_select", 5, 3, []any{int64(1), int64(3)}},
		{"csv", 5, 3, []any{int64(36), int64(81)}},
		{"headerless_csv", 5, 3, []any{int64(36), int64(81)}},
		{"fixed_width", 5, 3, []any{int64(36), int64(81)}},
		{"xlsx", 5, 1, nil},
		{"parquet", 0, 1, nil},
		{"csv", 0, 1, nil},
	} {
		rows, nShards := assignFileShards(objects(), c.format, 40, 50, c.offset, "s", 0)
		if nShards != c.wantShards || len(rows) != c.wantShards {
			t.Errorf("%s, shard_offset %d: %d shards in %d rows, want %d", c.format, c.offset, nShards, len(rows), c.wantShards)
			continue
		}
		if c.wantSecond != nil && !reflect.DeepEqual(rows[1][3:5], c.wantSecond) {
			t.Errorf("%s, shard_offset %d: second shard %v, want %v", c.format, c.offset, rows[1][3:5], c.wantSecond)
		}
	}
}
