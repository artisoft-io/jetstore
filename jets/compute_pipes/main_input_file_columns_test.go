package compute_pipes

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/schema"
)

// A main input file's header against the run's first file's header
// (main_input_file_columns.go).
func TestCheckMainInputFileHeader(t *testing.T) {
	first := []string{"\ufeffid", "name", "", "amount"}
	for name, c := range map[string]struct {
		header []string
		want   string // a part of the error, or "" for none
	}{
		"the same header":                     {[]string{"id", "name", "FILLER", "amount"}, ""},
		"a column renamed in place":           {[]string{"id", "full_name", "", "amount"}, ""},
		"a column added at the end":           {[]string{"id", "name", "", "amount", "extra"}, ""},
		"a column missing at the end":         {[]string{"id", "name", ""}, ""},
		"two columns swapped":                 {[]string{"id", "amount", "", "name"}, "column 2 is 'amount' in the file and 'name' in the first file, which has 'amount' at column 4"},
		"a column inserted":                   {[]string{"id", "code", "name", "", "amount"}, "column 2 is 'code' in the file and 'name' in the first file, which the file has at column 3"},
		"a column removed before the end":     {[]string{"id", "", "amount"}, "column 2 is 'FILLER' in the file and 'name'"},
		"a column of the first moved to last": {[]string{"id", "x", "", "amount", "name"}, "which the file has at column 5"},
	} {
		err := checkMainInputFileHeader("in/b.csv", c.header, "in/a.csv", first)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: want an error saying %q, got %v", name, c.want, err)
		case c.want != "" && !strings.Contains(err.Error(), "'in/b.csv'"):
			t.Errorf("%s: the error does not name the file: %v", name, err)
		}
	}
}

// A file of the main input whose columns are in another order than the run's
// first file's is refused by the csv read, before any row is sent; the first
// file itself, the run's only reference, is not compared with its own header,
// and a merge channel's file is not checked.
func TestReadCsvFileChecksTheHeaderOfAnotherFile(t *testing.T) {
	read := func(key, data string, mainInput bool) (int, error) {
		cpCtx := ComputePipesContextTestBuilder{
			Compression:  "none",
			CpipesMode:   "sharding",
			Delimiter:    ',',
			Format:       "csv",
			InputColumns: []string{"id", "name", "amount"},
		}.build()
		mi := cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput
		mi.FileHeader, mi.FileHeaderKey = []string{"id", "name", "amount"}, "in/a.csv"
		fileName := &FileName{InFileKeyInfo: FileKeyInfo{key: key, size: len(data)}}
		if !mainInput {
			fileName.ReadChannel = &cpCtx.CpConfig.PipesConfig[0].InputChannel
		}
		ch := make(chan []any, 10)
		_, _, err := cpCtx.ReadCsvFile(fileName, bytes.NewReader([]byte(data)), nil, nil, ch, nil)
		close(ch)
		n := 0
		for range ch {
			n++
		}
		return n, err
	}
	n, err := read("in/b.csv", "id,amount,name\n1,10,x\n2,20,y\n", true)
	if err == nil || !strings.Contains(err.Error(), "'in/b.csv' has its columns in another order") || n != 0 {
		t.Errorf("a file with its columns swapped: %d rows sent, %v", n, err)
	}
	if n, err = read("in/b.csv", "id,name,amount\n1,x,10\n2,y,20\n", true); err != nil || n != 2 {
		t.Errorf("a file with the first file's header: %d rows, %v", n, err)
	}
	if n, err = read("in/a.csv", "id,amount,name\n1,10,x\n", true); err != nil || n != 1 {
		t.Errorf("the first file itself: %d rows, %v", n, err)
	}
	if n, err = read("in/m.csv", "id,amount,name\n1,10,x\n", false); err != nil || n != 1 {
		t.Errorf("a merge channel's file: %d rows, %v", n, err)
	}
}

// A parquet file of the main input with other columns than the node's first
// file, when none are declared (main_input_file_columns.go).
func TestCheckParquetFileColumns(t *testing.T) {
	first := &parquetFirstFile{key: "in/a.parquet", columns: []string{"id", "name", "amount"}}
	if err := checkParquetFileColumns("in/b.parquet", []string{"amount", "id", "name"}, first); err != nil {
		t.Errorf("the same columns in another order: %v", err)
	}
	if err := checkParquetFileColumns("in/a.parquet", []string{"id"}, first); err != nil {
		t.Errorf("the first file itself: %v", err)
	}
	if err := checkParquetFileColumns("in/b.parquet", []string{"id"}, nil); err != nil {
		t.Errorf("columns declared: %v", err)
	}
	err := checkParquetFileColumns("in/b.parquet", []string{"id", "name", "amount", "code"}, first)
	if err == nil || !strings.Contains(err.Error(), "it has 'code', which the first file does not") ||
		!strings.Contains(err.Error(), "'in/b.parquet'") {
		t.Errorf("an extra column: %v", err)
	}
	err = checkParquetFileColumns("in/b.parquet", []string{"id", "amount"}, first)
	if err == nil || !strings.Contains(err.Error(), "it does not have 'name', which the first file has") {
		t.Errorf("a missing column: %v", err)
	}
}

// A node of a parquet sharding step with no columns declared refuses a file
// with a column its first file does not have, where until 2026-12-14 the file
// was read without it; with the columns declared, the extra column is not read,
// as before.
func TestAParquetNodeRefusesAFileWithOtherColumnsThanItsFirst(t *testing.T) {
	first := repeatedFieldParquetFile(t, "part0001.parquet", []string{"a", "b"}, []string{"A1", "B1"})
	second := repeatedFieldParquetFile(t, "part0002.parquet", []string{"b", "a", "c"}, []string{"b2", "a2", "c2"})
	res := loadParquetMainInput(t, parquetLoadCase{files: []string{first, second}})
	if res.loaderErr == nil || !strings.Contains(res.loaderErr.Error(), "'in/part0002.parquet' has other columns") ||
		!strings.Contains(res.loaderErr.Error(), "it has 'c'") {
		t.Errorf("no columns declared: rows %v, error %v", res.rows, res.loaderErr)
	}
	res = loadParquetMainInput(t, parquetLoadCase{declared: []string{"a", "b"}, files: []string{first, second}})
	if res.loaderErr != nil || len(res.rows) != 2 {
		t.Errorf("columns declared: rows %v, error %v", res.rows, res.loaderErr)
	}
}

// The xlsx read checks the header of another file of the main input as the csv
// read does, from the cells of its header row.
func TestReadXlsxFileChecksTheHeaderOfAnotherFile(t *testing.T) {
	read := func(key string, sheet [][]string) error {
		path := writeTestWorkbook(t, t.TempDir(), []string{"Data"}, [][][]string{sheet})
		local := filepath.Join(t.TempDir(), "local.xlsx")
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(local, b, 0o644); err != nil {
			t.Fatal(err)
		}
		cpCtx := xlsxTestContext([]string{"id", "name", "amount"})
		mi := cpCtx.CpConfig.CommonRuntimeArgs.SourcesConfig.MainInput
		mi.FileHeader, mi.FileHeaderKey = []string{"id", "name", "amount"}, "in/a.xlsx"
		ch := make(chan []any, 16)
		_, _, err = cpCtx.ReadXlsxFile(&FileName{LocalFileName: local, InFileKeyInfo: FileKeyInfo{key: key}}, nil,
			nil, nil, ch, nil)
		close(ch)
		return err
	}
	if err := read("in/b.xlsx", [][]string{{"id", "amount", "name"}, {"1", "10", "x"}}); err == nil ||
		!strings.Contains(err.Error(), "'in/b.xlsx' has its columns in another order") {
		t.Errorf("a file with its columns swapped: %v", err)
	}
	if err := read("in/b.xlsx", [][]string{{"id", "name", "amount"}, {"1", "x", "10"}}); err != nil {
		t.Errorf("a file with the first file's header: %v", err)
	}
}

// The sharding start keeps the header it read from the first file, with its
// key, for the nodes, whether it gives the main input its columns or what
// input_columns selects from.
func TestTheShardingStartKeepsTheFirstFilesHeader(t *testing.T) {
	cpss := &CpipesStartup{}
	header := []string{"x", "y"}
	cpss.takeFileHeader(header, "in/f.csv")
	header[0] = "changed"
	if ff := cpss.firstFile; ff == nil || !slices.Equal(ff.header, []string{"x", "y"}) || ff.key != "in/f.csv" {
		t.Errorf("the header kept is %+v", ff)
	}
	cpss = &CpipesStartup{inputColumnsSelection: &inputColumnsSelection{names: []string{"y"}}}
	cpss.takeFileHeader([]string{"x", "y"}, "in/g.csv")
	if ff := cpss.firstFile; ff == nil || !slices.Equal(ff.header, []string{"x", "y"}) || ff.key != "in/g.csv" {
		t.Errorf("with input_columns, the header kept is %+v", ff)
	}
}

// A repeated name among a parquet main input's declared columns is refused at
// the start; a csv main input keeps it, its original names recorded.
func TestTheStartRefusesRepeatedParquetColumns(t *testing.T) {
	cpss := &CpipesStartup{}
	if err := cpss.takeUniquefiedColumns("parquet", schema.NewHeadersUniquefied([]string{"a", "b", "a", "b", "c"})); err == nil ||
		!strings.Contains(err.Error(), "'a', 'b' more than once") {
		t.Errorf("parquet with a and b twice: %v", err)
	}
	if err := cpss.takeUniquefiedColumns("parquet_select", schema.NewHeadersUniquefied([]string{"a", "b"})); err != nil {
		t.Errorf("parquet with unique columns: %v", err)
	}
	if err := cpss.takeUniquefiedColumns("headerless_csv", schema.NewHeadersUniquefied([]string{"Filler", "x", "Filler"})); err != nil {
		t.Errorf("headerless csv with Filler twice: %v", err)
	}
	if !slices.Equal(cpss.InputColumnsOriginal, []string{"Filler", "x", "Filler"}) {
		t.Errorf("the original names kept are %v", cpss.InputColumnsOriginal)
	}
}
