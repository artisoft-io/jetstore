package compute_pipes

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"
)

// The sharding step of a parquet main input with no columns declared (no
// source_config.input_columns_json, no schema provider columns) reads its first
// file whole, and the columns are taken from that file's schema
// (StartComputePipes). Until 2026-12-13 the read counted its columns as the
// declared ones less the partfile_key_component and input_row columns, which
// with none declared is negative: the read panicked on its first row when the
// pipeline added a column to input_row or had a partfile_key_component.
func TestAParquetMainInputWithNoColumnsIsReadWhole(t *testing.T) {
	path := decimalParquetFile(t)
	for _, tc := range []struct {
		what      string
		added     []string
		partFiles []CompiledPartFileComponent
		want      []any
	}{
		{"nothing added", nil, nil, []any{"Ann", "123.45", "0.0525"}},
		{"a column added to input_row", []string{"jets:key"}, nil, []any{"Ann", "123.45", "0.0525", nil}},
		{"a partfile_key_component", nil,
			[]CompiledPartFileComponent{{ColumnName: "layout", Regex: regexp.MustCompile(`layout=(.*?)\/`)}},
			[]any{"Ann", "123.45", "0.0525", "L1"}},
		{"both", []string{"jets:key", "session_id"},
			[]CompiledPartFileComponent{{ColumnName: "layout", Regex: regexp.MustCompile(`layout=(.*?)\/`)}},
			[]any{"Ann", "123.45", "0.0525", "L1", nil, nil}},
	} {
		t.Run(tc.what, func(t *testing.T) {
			cpCtx := ComputePipesContextTestBuilder{
				CpipesMode:            "sharding",
				Format:                "parquet",
				AddionalInputHeaders:  tc.added,
				PartFileKeyComponents: tc.partFiles,
			}.build()
			fh, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer fh.Close()
			ch := make(chan []any, 10)
			var n int64
			func() {
				defer func() {
					if r := recover(); r != nil {
						err = errPanic{r}
					}
				}()
				n, err = cpCtx.ReadParquetFileV2(&FileName{LocalFileName: path,
					InFileKeyInfo: FileKeyInfo{key: "in/layout=L1/" + filepath.Base(path)}}, fh, 4, nil, nil, nil, ch)
			}()
			close(ch)
			if err != nil {
				t.Fatalf("the read failed: %v", err)
			}
			var got [][]any
			for row := range ch {
				got = append(got, row)
			}
			if want := [][]any{tc.want}; n != 1 || !reflect.DeepEqual(got, want) {
				t.Fatalf("read %d rows %v, want %v", n, got, want)
			}
			// The columns taken from the file name each of those values: the
			// file's, the partfile_key_component's, then input_row's.
			columns := parquetInputColumns([]string{"name", "amount", "rate"}, cpCtx)
			if len(columns) != len(tc.want) {
				t.Fatalf("columns %v for a record of %d values", columns, len(tc.want))
			}
			for i, c := range columns {
				for j, pf := range tc.partFiles {
					if c == pf.ColumnName && got[0][i] != "L1" {
						t.Errorf("column %s (%d, partfile_key_component %d) holds %v", c, i, j, got[0][i])
					}
				}
			}
		})
	}
}

type errPanic struct{ r any }

func (e errPanic) Error() string { return fmt.Sprint("panic: ", e.r) }
