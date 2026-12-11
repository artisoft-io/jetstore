package compute_pipes

import (
	"bytes"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/csv"
)

// writeCsvPartition writes rows with WriteCsvPartition to an output channel of
// type typ and format format whose spec lists columns, and returns the file.
func writeCsvPartition(t *testing.T, typ, format string, columns []string, rows [][]any) string {
	t.Helper()
	ch := make(chan []any, len(rows))
	for _, r := range rows {
		ch <- r
	}
	close(ch)
	w := &S3DeviceWriter{
		source: &InputChannel{Channel: ch},
		spec: &TransformationSpec{OutputChannel: OutputChannelConfig{
			Type: typ, Format: format, Compression: "none", Name: "out"}},
		outputCh: &OutputChannel{Config: &ChannelSpec{Name: "out", Columns: columns}},
		errCh:    make(chan error, 1),
		doneCh:   make(chan struct{}),
	}
	var buf bytes.Buffer
	w.WriteCsvPartition(&buf)
	select {
	case err := <-w.errCh:
		t.Fatalf("WriteCsvPartition: %v", err)
	default:
	}
	return buf.String()
}

// A stage file in csv format carries its channel spec's header, and is read with
// the header setting the number of fields of every row. Its rows shorter than the
// spec (a channel listing more columns than its records carry) made the next read
// fail with "wrong number of fields"; they are padded with empty values.
func TestStageCsvRowsArePaddedToTheHeader(t *testing.T) {
	got := writeCsvPartition(t, "stage", "csv", []string{"a", "b", "c"},
		[][]any{{"1", "2"}, {"3", nil, "4"}})
	if want := "a,b,c\n1,2,\n3,,4\n"; got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
	r := csv.NewReader(strings.NewReader(got))
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("the file does not read back: %v", err)
	}
	if len(records) != 3 {
		t.Errorf("read %d records, want 3", len(records))
	}
}

// Other files are written as their rows are.
func TestOtherCsvRowsAreWrittenAtTheirLength(t *testing.T) {
	for _, c := range []struct{ typ, format, want string }{
		{"stage", "headerless_csv", "1,2\n"},
		{"output", "csv", "a,b,c\n1,2\n"},
	} {
		if got := writeCsvPartition(t, c.typ, c.format, []string{"a", "b", "c"}, [][]any{{"1", "2"}}); got != c.want {
			t.Errorf("%s %s: file = %q, want %q", c.typ, c.format, got, c.want)
		}
	}
}
