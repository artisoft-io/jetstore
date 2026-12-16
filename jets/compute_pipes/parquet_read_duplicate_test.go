package compute_pipes

import (
	"strings"
	"testing"
)

// A parquet read of columns naming one column twice is refused, naming the
// column, before any row is read. The record reader reads each field once, so
// until 2026-12-13 the second mention was dropped and every later column's
// value moved one position left, the last one left null.
func TestAParquetReadNamingAColumnTwiceIsRefused(t *testing.T) {
	path := decimalParquetFile(t)
	got, err := readParquetColumns(t, path, []string{"name", "amount", "name", "rate"}, nil)
	if err == nil {
		t.Fatalf("the read was not refused, rows %v", got)
	}
	if !strings.Contains(err.Error(), "'name'") || !strings.Contains(err.Error(), "twice") {
		t.Errorf("the refusal %q does not name the column listed twice", err)
	}
	if len(got) > 0 {
		t.Errorf("rows were read before the refusal: %v", got)
	}
}
