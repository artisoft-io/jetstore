package compute_pipes

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/golang/snappy"
)

// A merge channel reads its files with its own settings. Until 2026-11-28
// loadMergeInput chose the reader by the merge channel's format and the reader
// then read every other setting, the format included, from the main input
// channel (pipes_config[0].input_channel): a merge channel whose files differ
// from the main input's in format, delimiter or compression lost its first row
// or read its header as data, read each row as one column, or failed to read.
func TestAMergeChannelReadsWithItsOwnSettings(t *testing.T) {
	rows := [][]any{{"a", "b", "c", "d"}, {"e", "f", "g", "h"}}
	for _, c := range []struct {
		name  string
		merge FileConfig
		file  []byte
	}{
		{"its own format", FileConfig{Format: "headerless_csv", Delimiter: ',', Compression: "none"},
			[]byte("a,b,c,d\ne,f,g,h\n")},
		{"its own delimiter", FileConfig{Format: "csv", Delimiter: '|', Compression: "none"},
			[]byte("w|x|y|z\na|b|c|d\ne|f|g|h\n")},
		// Repeated, so that snappy compresses it: a block too small to gain
		// is stored as it is, and a reader ignoring the compression reads it.
		{"its own compression", FileConfig{Format: "csv", Delimiter: ',', Compression: "snappy"},
			snappyBytes(t, "w,x,y,z\n"+strings.Repeat("a,b,c,d\n", 20)+"e,f,g,h\n")},
	} {
		t.Run(c.name, func(t *testing.T) {
			// The main input: a csv file with a header line, ',' delimited, not compressed.
			cpCtx := mergeTestContext([]string{"w", "x", "y", "z"})
			mergeChannel := &InputChannelConfig{Name: "merge_in", Type: "stage", FileConfig: c.merge}
			got, err := readMergeChannel(t, cpCtx, mergeChannel, c.file)
			if err != nil {
				t.Fatalf("loadMergeInput: %v", err)
			}
			want := rows
			if c.merge.Compression == "snappy" {
				want = [][]any{}
				for range 20 {
					want = append(want, rows[0])
				}
				want = append(want, rows[1])
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("the merge channel read %v, want %v", got, want)
			}
		})
	}
}

// The main input's own additions to its rows are not a merge channel's: the
// columns taken from a part file's key and the placeholders of the columns
// added to input_row are appended to the main input's rows only.
func TestAMergeChannelRowHasOnlyItsOwnColumns(t *testing.T) {
	cpCtx := mergeTestContext([]string{"w", "x", "y", "z"})
	cpCtx.CpipesMode = "sharding"
	cpCtx.CpConfig.CommonRuntimeArgs.CpipesMode = "sharding"
	cpCtx.AddionalInputHeaders = []string{"added"}
	cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput.InputColumns = []string{"w", "x", "y", "z", "u", "v", "added"}
	mergeChannel := &InputChannelConfig{Name: "merge_in", Type: "stage",
		FileConfig: FileConfig{Format: "csv", Delimiter: ',', Compression: "none"}}
	got, err := readMergeChannel(t, cpCtx, mergeChannel, []byte("w,x,y,z\na,b,c,d\n"))
	if err != nil {
		t.Fatalf("loadMergeInput: %v", err)
	}
	if want := [][]any{{"a", "b", "c", "d"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("the merge channel read %v, want %v", got, want)
	}
}

// The start settles each merge channel's settings as it does a stage main
// input's: its own, then its schema provider's, then the stage defaults, and
// never the main input channel's. Its schema provider is read, not written.
func TestTheStartResolvesEachMergeChannel(t *testing.T) {
	pipe := func(merges ...InputChannelConfig) []PipeSpec {
		return []PipeSpec{{
			Type: "fan_out",
			InputChannel: InputChannelConfig{Name: "input_row", Type: "stage",
				FileConfig:    FileConfig{Format: "csv", Delimiter: '|', Compression: "none"},
				MergeChannels: merges},
			Apply: []TransformationSpec{{
				Type:          "map_record",
				OutputChannel: OutputChannelConfig{Name: "mapped_row"},
			}},
		}}
	}
	sp := &SchemaProviderSpec{Key: "sp", Type: "default",
		FileConfig: FileConfig{Format: "csv", Delimiter: '\t', Compression: "none"}}
	pipes := pipe(
		InputChannelConfig{Name: "unset", Type: "stage"},
		InputChannelConfig{Name: "from_provider", Type: "stage", SchemaProvider: "sp",
			FileConfig: FileConfig{Encoding: "UTF-16LE"}},
		InputChannelConfig{Name: "authored", Type: "stage",
			FileConfig: FileConfig{Format: "csv", Delimiter: ';', Compression: "none"}},
	)
	cpConfig := &ComputePipesConfig{PipesConfig: pipes, SchemaProviders: []*SchemaProviderSpec{sp}}
	if err := (&CpipesStartup{}).ValidatePipeSpecConfig(cpConfig, pipes); err != nil {
		t.Fatalf("ValidatePipeSpecConfig: %v", err)
	}
	type settings struct {
		Format, Compression, Encoding string
		Delimiter                     rune
	}
	want := map[string]settings{
		"unset":         {"headerless_csv", "snappy", "", ','},
		"from_provider": {"csv", "none", "UTF-16LE", '\t'},
		"authored":      {"csv", "none", "", ';'},
	}
	for _, mc := range pipes[0].InputChannel.MergeChannels {
		got := settings{mc.Format, mc.Compression, mc.Encoding, mc.Delimiter}
		if got != want[mc.Name] {
			t.Errorf("merge channel %s resolved to %+v, want %+v", mc.Name, got, want[mc.Name])
		}
	}
	if sp.Encoding != "" {
		t.Errorf("a merge channel's encoding was written onto its schema provider: %q", sp.Encoding)
	}

	missing := pipe(InputChannelConfig{Name: "m", Type: "stage", SchemaProvider: "nowhere"})
	err := (&CpipesStartup{}).ValidatePipeSpecConfig(&ComputePipesConfig{PipesConfig: missing}, missing)
	if err == nil || !strings.Contains(err.Error(), "nowhere") {
		t.Errorf("a merge channel naming a schema provider that does not exist: got %v", err)
	}
}

// mergeTestContext is a reducing node whose main input is a csv file with a
// header line, ',' delimited and not compressed, and whose one merge channel,
// merge_in, has the given columns.
func mergeTestContext(columns []string) *ComputePipesContext {
	cpCtx := ComputePipesContextTestBuilder{
		Compression:  "none",
		CpipesMode:   "reducing",
		Delimiter:    ',',
		Format:       "csv",
		InputColumns: columns,
	}.build()
	cpCtx.Done = make(chan struct{})
	cpCtx.CpConfig.Channels = []ChannelSpec{{Name: "merge_in", Columns: columns}}
	cpCtx.ChResults = &ChannelResults{LoadFromS3FilesResultCh: make(chan LoadFromS3FilesResult, 10)}
	return cpCtx
}

// readMergeChannel has loadMergeInput read one file through mergeChannel and
// returns the rows it sent, and the error it reported to the node.
func readMergeChannel(t *testing.T, cpCtx *ComputePipesContext, mergeChannel *InputChannelConfig,
	file []byte) ([][]any, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "part0001")
	if err := os.WriteFile(path, file, 0o644); err != nil {
		t.Fatal(err)
	}
	fileNamesCh := make(chan FileName, 1)
	fileNamesCh <- FileName{LocalFileName: path,
		InFileKeyInfo: FileKeyInfo{key: "stage/part0001", size: len(file)}}
	close(fileNamesCh)

	ch := make(chan []any, 50)
	err := cpCtx.loadMergeInput(ch, mergeChannel, fileNamesCh)
	var got [][]any
	for row := range ch {
		got = append(got, row)
	}
	close(cpCtx.ChResults.LoadFromS3FilesResultCh)
	for r := range cpCtx.ChResults.LoadFromS3FilesResultCh {
		if r.Err != nil && err == nil {
			err = r.Err
		}
	}
	return got, err
}

func snappyBytes(t *testing.T, s string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := snappy.NewBufferedWriter(&buf)
	if _, err := w.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
