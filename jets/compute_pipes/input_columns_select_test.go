package compute_pipes

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// input_columns on a csv or xlsx main input selects by name from the columns the
// main input would have without it (input_columns_json, else the schema
// provider's columns, else the first file's header), made unique as the run
// makes them. The sharding start resolves each name to its position in the file
// and gives the positions to the reader as reorder_columns_on_read. Until
// 2026-12-13 the start refused input_columns on csv and xlsx.

func TestInputColumnsAreResolvedToFilePositions(t *testing.T) {
	for what, c := range map[string]struct {
		base    []string
		names   []string
		reorder []int
		want    []int
		refusal []string
	}{
		"a subset in another order": {
			[]string{"id", "name", "amount", "extra"}, []string{"amount", "id"}, nil, []int{2, 0}, nil},
		"a repeated header name, as the run makes it unique": {
			[]string{"id", "name", "amount", "name"}, []string{"name_2", "name", "id"}, nil, []int{3, 1, 0}, nil},
		"a byte order mark before the first name": {
			[]string{"\ufeffid", "name"}, []string{"name", "id"}, nil, []int{1, 0}, nil},
		"through the schema provider's reorder (a layout in another order in the file)": {
			[]string{"a", "b", "c"}, []string{"c", "a"}, []int{2, 3, 1}, []int{1, 2}, nil},
		"names the columns lack, one differing in case": {
			[]string{"Id", "name"}, []string{"id", "name", "zzz"}, nil, nil,
			[]string{"input_channel 'in'", "column 'id' (there is a 'Id'", "column 'zzz'", "is not found", "(the test)"}},
		"a name made unique twice": {
			[]string{"a", "a", "a_2"}, []string{"a_2"}, nil, nil, []string{"'a_2'", "positions [1 2]"}},
		"a reorder of another length": {
			[]string{"a", "b", "c"}, []string{"a"}, []int{1, 0}, nil, []string{"2 positions for its 3 columns"}},
	} {
		sel := &inputColumnsSelection{channel: "in", names: c.names, base: c.base, baseSource: "the test"}
		got, err := sel.filePositions(c.reorder)
		if c.refusal != nil {
			if err == nil {
				t.Errorf("%s: positions %v; want a refusal", what, got)
				continue
			}
			for _, s := range c.refusal {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("%s: the refusal %q does not say %s", what, err, s)
				}
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: positions %v, %v; want %v", what, got, err, c.want)
		}
	}
}

// The sharding start reads the first file's header for what input_columns
// selects from when nothing is declared, and gives the positions to the schema
// provider the nodes read, and to the input channel, replacing a reorder the
// schema provider had. Without input_columns nothing changes: the header is read
// when no columns are declared, and is the main input's columns.
func TestTheShardingStartGivesTheSelectionToTheReader(t *testing.T) {
	// Without input_columns
	cpss := &CpipesStartup{}
	if !cpss.needsFileHeader() {
		t.Error("no columns declared: the header is not read")
	}
	cpss.takeFileHeader([]string{"x", "y"}, "in/f.csv")
	if !reflect.DeepEqual(cpss.InputColumns, []string{"x", "y"}) || cpss.needsFileHeader() {
		t.Errorf("the header read gives the columns %v", cpss.InputColumns)
	}
	sp := &SchemaProviderSpec{FileConfig: FileConfig{Format: "csv", ReorderColumnsOnRead: []int{1, 0}}}
	ic := &InputChannelConfig{}
	if err := cpss.selectInputColumnsByName(sp, ic); err != nil || !reflect.DeepEqual(sp.ReorderColumnsOnRead, []int{1, 0}) ||
		ic.ReorderColumnsOnRead != nil {
		t.Errorf("without input_columns: %v, the reorder %v and %v; want it unchanged", err, sp.ReorderColumnsOnRead,
			ic.ReorderColumnsOnRead)
	}

	// With input_columns selecting from the first file's header
	cpss = &CpipesStartup{InputColumns: []string{"amount", "id"},
		inputColumnsSelection: &inputColumnsSelection{channel: "input_row", names: []string{"amount", "id"},
			baseSource: "the first file's header"}}
	if !cpss.needsFileHeader() {
		t.Error("input_columns with nothing declared: the header is not read")
	}
	sp = &SchemaProviderSpec{FileConfig: FileConfig{Format: "csv"}}
	if err := cpss.selectInputColumnsByName(sp, ic); err == nil || !strings.Contains(err.Error(), "no header") {
		t.Errorf("no header read: %v; want a refusal", err)
	}
	headers := &SchemaProviderSpec{Key: "sp", Headers: []string{"x", "id", "amount"}, FileConfig: FileConfig{Format: "csv"}}
	fromHeaders := &CpipesStartup{inputColumnsSelection: &inputColumnsSelection{channel: "input_row",
		names: []string{"amount", "id"}}}
	if err := fromHeaders.selectInputColumnsByName(headers, &InputChannelConfig{}); err != nil ||
		!reflect.DeepEqual(headers.ReorderColumnsOnRead, []int{2, 1}) {
		t.Errorf("no header read, the schema provider's headers: %v, positions %v; want [2 1]", err, headers.ReorderColumnsOnRead)
	}
	cpss.takeFileHeader([]string{"id", "name", "amount"}, "in/f.csv")
	if !reflect.DeepEqual(cpss.InputColumns, []string{"amount", "id"}) {
		t.Errorf("the header replaced the columns input_columns names: %v", cpss.InputColumns)
	}
	if err := cpss.selectInputColumnsByName(sp, ic); err != nil {
		t.Fatal(err)
	}
	if want := []int{2, 0}; !reflect.DeepEqual(sp.ReorderColumnsOnRead, want) || !reflect.DeepEqual(ic.ReorderColumnsOnRead, want) {
		t.Errorf("the positions given %v and %v, want %v", sp.ReorderColumnsOnRead, ic.ReorderColumnsOnRead, want)
	}
}

// selectedValues returns, for each name, its values in rows read whole under
// columns: what the run without input_columns gives that name.
func selectedValues(rows [][]any, columns, names []string) [][]any {
	at := make(map[string]int, len(columns))
	for i, c := range columns {
		at[c] = i
	}
	out := make([][]any, len(rows))
	for r, row := range rows {
		for _, n := range names {
			out[r] = append(out[r], row[at[n]])
		}
	}
	return out
}

// What a column input_columns retains holds is what the same run without
// input_columns gives that name: read whole under the main input's columns, and
// read with the selection's positions under the names it retains.
func TestACsvColumnInputColumnsRetainsHoldsWhatTheRunWithoutItGivesThatName(t *testing.T) {
	for what, c := range map[string]struct {
		base    []string // the main input's columns without input_columns
		reorder []int    // the registration's, without input_columns
		drop    bool
		names   []string
		data    string
	}{
		"from the header": {
			[]string{"id", "name", "amount", "extra"}, nil, false, []string{"amount", "id"},
			"id,name,amount,extra\n1,Ann,10,x\n2,Bob,20,y\n"},
		"a short row (variable_fields_per_record)": {
			[]string{"id", "name", "amount"}, nil, false, []string{"amount", "name"},
			"id,name,amount\n1,Ann,10\n2,Bob\n"},
		"a repeated header name": {
			[]string{"id", "v", "v_2"}, nil, false, []string{"v_2", "id"},
			"id,v,v\n1,first,second\n"},
		"a declared layout in another order in the file, with excess columns": {
			[]string{"a", "b", "c"}, []int{2, 3, 1}, true, []string{"c", "a"},
			"z,c,a,b,extra\n0,C1,A1,B1,E1\n"},
		"a declared layout whose names the header does not carry (discard_file_headers)": {
			[]string{"a", "b"}, nil, true, []string{"b"},
			"X,Y,Z\n1,2,3\n"},
	} {
		whole, err := readCsvReorder(t, csvReorderCase{inputColumns: c.base, reorder: c.reorder, drop: c.drop, data: c.data})
		if err != nil {
			t.Fatalf("%s: the read without input_columns: %v", what, err)
		}
		sel := &inputColumnsSelection{channel: "input_row", names: c.names, base: c.base, baseSource: "the test"}
		positions, err := sel.filePositions(c.reorder)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		selected, err := readCsvReorder(t, csvReorderCase{inputColumns: c.names, reorder: positions, drop: c.drop, data: c.data})
		if err != nil {
			t.Fatalf("%s: the read with input_columns: %v", what, err)
		}
		if want := selectedValues(whole, c.base, c.names); !reflect.DeepEqual(selected, want) {
			t.Errorf("%s: input_columns read %v, want %v", what, selected, want)
		}
	}
}

// A byte range of a csv file past its start has no header: it is read at the
// positions the sharding start resolved from the first file's header, and its
// first line is a row.
func TestACsvRangeWithoutTheHeaderIsReadAtTheSamePositions(t *testing.T) {
	cpCtx := ComputePipesContextTestBuilder{
		Compression: "none", CpipesMode: "sharding", Delimiter: ',', Format: "csv",
		InputColumns: []string{"amount", "id"}, VariableFieldsPerRecord: true,
	}.build()
	data := "3,Cy,30,z\n4,Di,40,w\n"
	out := make(chan []any, 8)
	_, _, err := cpCtx.ReadCsvFile(&FileName{InFileKeyInfo: FileKeyInfo{key: "in/f.csv", start: 100, end: 100 + len(data),
		size: 100 + len(data)}}, strings.NewReader(data), nil, []int{2, 0}, out, nil)
	close(out)
	if err != nil {
		t.Fatal(err)
	}
	var rows [][]any
	for r := range out {
		rows = append(rows, r)
	}
	if want := [][]any{{"30", "3"}, {"40", "4"}}; !reflect.DeepEqual(rows, want) {
		t.Errorf("rows %v, want %v", rows, want)
	}
}

// The same for xlsx, and each retained column is cast by its own name.
func TestAnXlsxColumnInputColumnsRetainsHoldsWhatTheRunWithoutItGivesThatName(t *testing.T) {
	sheet := [][]string{{"id", "name", "amount"}, {"1", "Ann", "10"}, {"2", "Bob", "20"}}
	path := writeTestWorkbook(t, t.TempDir(), []string{"Data"}, [][][]string{sheet})
	header, err := GetRawHeadersXlsx(false, path, "")
	if err != nil {
		t.Fatal(err)
	}
	whole := readXlsxRows(t, path, header, "")
	names := []string{"amount", "id"}
	sel := &inputColumnsSelection{channel: "input_row", names: names, base: header, baseSource: "the test"}
	positions, err := sel.filePositions(nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := selectedValues(whole, header, names); !reflect.DeepEqual(want, [][]any{{"10", "1"}, {"20", "2"}}) {
		t.Fatalf("the read without input_columns gives %v", want)
	}
	local := copyToTemp(t, path)
	out := make(chan []any, 8)
	_, _, err = xlsxTestContext(names).ReadXlsxFile(&FileName{LocalFileName: local}, nil,
		[]*CastToRdfTxtFnc{intCast("amount"), nil}, positions, out, nil)
	close(out)
	if err != nil {
		t.Fatal(err)
	}
	var rows [][]any
	for r := range out {
		rows = append(rows, r)
	}
	if want := [][]any{{10, "1"}, {20, "2"}}; !reflect.DeepEqual(rows, want) {
		t.Errorf("rows %#v, want %#v", rows, want)
	}
}

// copyToTemp copies path into the test's temp dir: the xlsx reader removes the
// file it reads.
func copyToTemp(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), filepath.Base(path))
	if err := os.WriteFile(local, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return local
}
