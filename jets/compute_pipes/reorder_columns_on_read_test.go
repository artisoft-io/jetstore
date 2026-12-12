package compute_pipes

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// reorder_columns_on_read gives, for each of the channel's file columns, its
// position in the file. A registration sends it alone when a file has the
// layout's columns in another order, and with drop_excedent_headers when the
// file has more columns than the layout, so a position may be past the layout's
// column count. The csv and xlsx readers take the file's fields in the channel's
// order first, then cast each by its channel column. Until 2026-12-11 they cast
// the file's fields by file position and reordered the record after, so a typed
// column got another column's cast, and a position past the layout's columns read
// a partfile key or added column, or past the record's end, a panic.

// reorderTestRead runs read, turning a panic into an error, so that a reader
// that panics fails its test rather than the test binary.
func reorderTestRead(read func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return read()
}

type csvReorderCase struct {
	inputColumns []string
	partFileKeys []CompiledPartFileComponent
	addedColumns []string
	casts        []*CastToRdfTxtFnc
	reorder      []int
	drop         bool
	data         string
	fileKey      string
}

// readCsvReorder reads c.data as the main input of a sharding step and returns
// the records the reader sent.
func readCsvReorder(t *testing.T, c csvReorderCase) ([][]any, error) {
	t.Helper()
	cpCtx := ComputePipesContextTestBuilder{
		AddionalInputHeaders:    c.addedColumns,
		Compression:             "none",
		CpipesMode:              "sharding",
		Delimiter:               ',',
		Format:                  "csv",
		InputColumns:            c.inputColumns,
		PartFileKeyComponents:   c.partFileKeys,
		VariableFieldsPerRecord: true,
	}.build()
	cpCtx.CpConfig.PipesConfig[0].InputChannel.DropExcedentHeaders = c.drop
	key := c.fileKey
	if key == "" {
		key = "in/file.csv"
	}
	out := make(chan []any, 16)
	err := reorderTestRead(func() error {
		_, _, err := cpCtx.ReadCsvFile(&FileName{InFileKeyInfo: FileKeyInfo{key: key, size: len(c.data)}},
			strings.NewReader(c.data), c.casts, c.reorder, out, nil)
		return err
	})
	close(out)
	var records [][]any
	for r := range out {
		records = append(records, r)
	}
	return records, err
}

func intCast(property string) *CastToRdfTxtFnc {
	return NewCastToRdfTxtFnc(property, "int", new(false))
}

// (a) With drop_excedent_headers, a position past the layout's column count: the
// file has a column the layout does not, first. Until 2026-12-11 the record was
// cut to the layout's three columns before the reorder read position 3: a panic.
func TestReorderWithDropReadsAPositionPastTheLayout(t *testing.T) {
	records, err := readCsvReorder(t, csvReorderCase{
		inputColumns: []string{"a", "b", "c"},
		reorder:      []int{2, 3, 1},
		drop:         true,
		data:         "z,c,a,b\n0,C1,A1,B1\n1,C2,A2,B2\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{{"A1", "B1", "C1"}, {"A2", "B2", "C2"}}
	if !reflect.DeepEqual(records, want) {
		t.Errorf("records %v, want %v", records, want)
	}
}

// (a) The same read with a partfile key component: the position past the layout's
// columns read the partfile key's value. Until 2026-12-11 column b got K1.
func TestReorderWithDropDoesNotReadThePartfileKey(t *testing.T) {
	records, err := readCsvReorder(t, csvReorderCase{
		inputColumns: []string{"a", "b", "c", "k"},
		partFileKeys: []CompiledPartFileComponent{{ColumnName: "k", Regex: regexp.MustCompile(`k=([^/]+)`)}},
		reorder:      []int{2, 3, 1},
		drop:         true,
		data:         "z,c,a,b\n0,C1,A1,B1\n",
		fileKey:      "in/k=K1/file.csv",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{{"A1", "B1", "C1", "K1"}}
	if !reflect.DeepEqual(records, want) {
		t.Errorf("records %v, want %v", records, want)
	}
}

// (b) Without drop_excedent_headers, typed columns: each value is cast by the
// channel column it lands in. Until 2026-12-11 the file's first field took column
// a's cast (none) and its second column b's (int), so a got the int 12 and b the
// text "7".
func TestReorderCastsEachValueByItsChannelColumn(t *testing.T) {
	records, err := readCsvReorder(t, csvReorderCase{
		inputColumns: []string{"a", "b"},
		casts:        []*CastToRdfTxtFnc{nil, intCast("b")},
		reorder:      []int{1, 0},
		data:         "b,a\n7,12\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{{"12", 7}}
	if !reflect.DeepEqual(records, want) {
		t.Errorf("records %#v, want %#v", records, want)
	}
}

// (b) The same, where the text column's value is not an int: until 2026-12-11 it
// took column b's int cast and the read failed.
func TestReorderDoesNotCastATextColumnAsAnother(t *testing.T) {
	records, err := readCsvReorder(t, csvReorderCase{
		inputColumns: []string{"a", "b"},
		casts:        []*CastToRdfTxtFnc{nil, intCast("b")},
		reorder:      []int{1, 0},
		data:         "b,a\n7,hello\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{{"hello", 7}}
	if !reflect.DeepEqual(records, want) {
		t.Errorf("records %#v, want %#v", records, want)
	}
}

// (c) A row shorter than the highest position: a column whose position is past
// the row is null. Until 2026-12-11, with drop_excedent_headers, the read panicked.
func TestReorderOfARowShorterThanItsPositions(t *testing.T) {
	records, err := readCsvReorder(t, csvReorderCase{
		inputColumns: []string{"a", "b", "c"},
		reorder:      []int{2, 3, 1},
		drop:         true,
		data:         "z,c,a,b\n0,C1\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{{nil, nil, "C1"}}
	if !reflect.DeepEqual(records, want) {
		t.Errorf("records %v, want %v", records, want)
	}
}

// (c) The same without drop_excedent_headers, which read correctly before
// 2026-12-11 too: kept as it is.
func TestReorderOfAShortRowWithoutDrop(t *testing.T) {
	records, err := readCsvReorder(t, csvReorderCase{
		inputColumns: []string{"a", "b", "c"},
		reorder:      []int{1, 2, 0},
		data:         "c,a,b\nC1\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{{nil, nil, "C1"}}
	if !reflect.DeepEqual(records, want) {
		t.Errorf("records %v, want %v", records, want)
	}
}

// A reorder alone, the file having the layout's columns in another order, with
// an added input column: the case that read correctly before 2026-12-11.
func TestReorderWithoutDrop(t *testing.T) {
	records, err := readCsvReorder(t, csvReorderCase{
		inputColumns: []string{"a", "b", "c", "extra"},
		addedColumns: []string{"extra"},
		reorder:      []int{1, 2, 0},
		data:         "c,a,b\nC1,A1,B1\nC2,A2,B2\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{{"A1", "B1", "C1", nil}, {"A2", "B2", "C2", nil}}
	if !reflect.DeepEqual(records, want) {
		t.Errorf("records %v, want %v", records, want)
	}
}

// No reorder: drop_excedent_headers cuts the row to the layout's columns, each
// cast by its position, as before 2026-12-11.
func TestNoReorderReadIsUnchanged(t *testing.T) {
	for _, c := range []struct {
		drop bool
		want [][]any
	}{
		{true, [][]any{{"x", 5}, {"y", nil}}},
		{false, [][]any{{"x", 5, "extra"}, {"y", nil}}},
	} {
		records, err := readCsvReorder(t, csvReorderCase{
			inputColumns: []string{"a", "b"},
			casts:        []*CastToRdfTxtFnc{nil, intCast("b")},
			drop:         c.drop,
			data:         "a,b\nx,5,extra\ny\n",
		})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(records, c.want) {
			t.Errorf("drop %v: records %#v, want %#v", c.drop, records, c.want)
		}
	}
}

// A reorder that does not give one position to each of the channel's file
// columns, or gives a negative one, is refused before any row is read.
func TestReorderOfTheWrongLengthIsRefused(t *testing.T) {
	for _, reorder := range [][]int{{1, 0}, {1, 0, 2, 3}, {1, -1, 0}} {
		records, err := readCsvReorder(t, csvReorderCase{
			inputColumns: []string{"a", "b", "c"},
			reorder:      reorder,
			drop:         true,
			data:         "c,a,b,z\nC1,A1,B1,0\n",
		})
		if err == nil || !strings.Contains(err.Error(), "reorder_columns_on_read") {
			t.Errorf("reorder %v: err %v, records %v; want reorder_columns_on_read refused", reorder, err, records)
		}
	}
}

// The xlsx reader reads its cells by position as the csv reader reads fields:
// the same reorder, past the layout's columns and with typed columns.
func TestXlsxReorderPastTheLayoutAndTyped(t *testing.T) {
	read := func(t *testing.T, sheet [][]string, inputColumns []string, casts []*CastToRdfTxtFnc,
		reorder []int) ([][]any, error) {
		path := writeTestWorkbook(t, t.TempDir(), []string{"Data"}, [][][]string{sheet})
		local := filepath.Join(t.TempDir(), "local.xlsx")
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(local, b, 0o644); err != nil {
			t.Fatal(err)
		}
		ch := make(chan []any, 16)
		err = reorderTestRead(func() error {
			_, _, err := xlsxTestContext(inputColumns).ReadXlsxFile(&FileName{LocalFileName: local}, nil,
				casts, reorder, ch, nil)
			return err
		})
		close(ch)
		var rows [][]any
		for r := range ch {
			rows = append(rows, r)
		}
		return rows, err
	}
	t.Run("past the layout", func(t *testing.T) {
		rows, err := read(t, [][]string{{"z", "c", "a", "b"}, {"0", "C1", "A1", "B1"}},
			[]string{"a", "b", "c"}, nil, []int{2, 3, 1})
		if err != nil {
			t.Fatal(err)
		}
		if want := [][]any{{"A1", "B1", "C1"}}; !reflect.DeepEqual(rows, want) {
			t.Errorf("rows %v, want %v", rows, want)
		}
	})
	t.Run("typed", func(t *testing.T) {
		rows, err := read(t, [][]string{{"b", "a"}, {"7", "hello"}},
			[]string{"a", "b"}, []*CastToRdfTxtFnc{nil, intCast("b")}, []int{1, 0})
		if err != nil {
			t.Fatal(err)
		}
		if want := [][]any{{"hello", 7}}; !reflect.DeepEqual(rows, want) {
			t.Errorf("rows %#v, want %#v", rows, want)
		}
	})
	t.Run("wrong length", func(t *testing.T) {
		_, err := read(t, [][]string{{"b", "a"}, {"7", "hello"}}, []string{"a", "b"}, nil, []int{1})
		if err == nil || !strings.Contains(err.Error(), "reorder_columns_on_read") {
			t.Errorf("err %v, want reorder_columns_on_read refused", err)
		}
	})
}

// A parquet file's columns are read by name, in the channel's order, so a reorder
// of the file's positions does not apply. Until 2026-12-11 it was applied to the
// record the read had already put in the channel's order, and scrambled it.
func TestParquetReadIgnoresTheReorder(t *testing.T) {
	path := parquetFileOfRows(t, "part0001", 2)
	cpCtx := ComputePipesContextTestBuilder{
		CpipesMode:   "sharding",
		Format:       "parquet",
		InputColumns: []string{"row", "name"},
	}.build()
	fh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	ch := make(chan []any, 10)
	if _, err := cpCtx.ReadParquetFileV2(&FileName{LocalFileName: path,
		InFileKeyInfo: FileKeyInfo{key: "main/part0001.parquet"}}, fh, 4, nil, nil, []int{1, 0}, ch); err != nil {
		t.Fatal(err)
	}
	close(ch)
	var rows [][]any
	for r := range ch {
		rows = append(rows, r)
	}
	if want := [][]any{{"0", "part"}, {"1", "part"}}; !reflect.DeepEqual(rows, want) {
		t.Errorf("rows %v, want %v", rows, want)
	}
}

// A fixed-width file's columns are the encoding's, which are the channel's, in
// the channel's order, so a reorder does not apply. Until 2026-12-11 it was
// applied to the record and scrambled it.
func TestFixedWidthReadIgnoresTheReorder(t *testing.T) {
	enc := &FixedWidthEncodingInfo{
		ColumnsMap: map[string]*[]*FixedWidthColumn{
			"": {{Start: 0, End: 3, ColumnName: "id"}, {Start: 3, End: 13, ColumnName: "name"},
				{Start: 13, End: 18, ColumnName: "code"}},
		},
		ColumnsOffsetMap: map[string]int{"": 0},
	}
	cpCtx := ComputePipesContextTestBuilder{
		Compression:  "none",
		CpipesMode:   "sharding",
		Format:       "fixed_width",
		InputColumns: []string{"id", "name", "code"},
	}.build()
	data := "001Ann       AB   \n"
	out := make(chan []any, 10)
	_, _, err := cpCtx.ReadFixedWidthFile(&FileName{InFileKeyInfo: FileKeyInfo{key: "k", size: len(data)}},
		strings.NewReader(data), enc, nil, []int{2, 0, 1}, out, nil)
	close(out)
	if err != nil {
		t.Fatal(err)
	}
	var records [][]any
	for r := range out {
		records = append(records, r)
	}
	if want := [][]any{{"001", "Ann", "AB"}}; !reflect.DeepEqual(records, want) {
		t.Errorf("records %v, want %v", records, want)
	}
}
