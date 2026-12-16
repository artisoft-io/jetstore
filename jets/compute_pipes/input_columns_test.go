package compute_pipes

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

// The sharding start takes the main input's columns from the fixed_width
// positions, then the main input channel's input_columns, then
// source_config.input_columns_json, then the schema provider's columns, and says
// which (mainInputColumns). input_columns applies to parquet, parquet_select, csv
// and xlsx, accepts env vars, and is checked again once they are substituted; on
// csv and xlsx it selects from the columns the main input would have without it.
func TestTheMainInputColumnsComeFromTheFirstSourceThatHasThem(t *testing.T) {
	spColumns := []SchemaColumnSpec{{Name: "a", Length: 1}, {Name: "b", Length: 2}, {Name: "c", Length: 3}}
	env := map[string]any{"$EXTRA": "e", "$EMPTY": "", "$A": "a"}
	channel := func(columns ...string) *InputChannelConfig {
		return &InputChannelConfig{Name: "input_row", Type: "input", InputColumns: columns}
	}
	for what, c := range map[string]struct {
		format     string
		ic         *InputChannelConfig
		icJson     string
		spColumns  []SchemaColumnSpec
		want       []string
		wantSource string
		refusal    []string // in the refusal, when refused
		wantBase   []string // what input_columns selects from, on csv and xlsx
	}{
		"fixed_width: its positions, before input_columns_json": {
			"fixed_width", channel(), `["x"]`, spColumns, []string{"a", "b", "c"}, "fixed_width", nil, nil},
		"fixed_width with input_columns": {
			"fixed_width", channel("a"), "", spColumns, nil, "",
			[]string{"input_channel 'input_row'", "fixed_width", "parquet, parquet_select, csv, xlsx"}, nil},
		"parquet: input_columns before input_columns_json": {
			"parquet", channel("c", "a"), `["a", "b"]`, spColumns, []string{"c", "a"}, "input_columns", nil, nil},
		"parquet_select: input_columns before the schema provider": {
			"parquet_select", channel("b"), "", spColumns, []string{"b"}, "input_columns", nil, nil},
		"parquet: input_columns with env vars": {
			"parquet", channel("$A", "x_$EXTRA"), "", nil, []string{"a", "x_e"}, "input_columns", nil, nil},
		"parquet: input_columns empty once substituted": {
			"parquet", channel("a", "$EMPTY"), "", nil, nil, "",
			[]string{"input_channel 'input_row'", "input_columns[1] is empty", "env substituted"}, nil},
		"parquet: input_columns naming a column twice once substituted": {
			"parquet", channel("a", "$A"), "", nil, nil, "",
			[]string{"input_channel 'input_row'", "'a' twice"}, nil},
		"csv: input_columns selects from input_columns_json": {
			"csv", channel("b"), `["a", "b"]`, spColumns, []string{"b"}, "selected by name from source_config input_columns_json",
			nil, []string{"a", "b"}},
		"csv: input_columns selects from the schema provider's columns": {
			"csv", channel("c", "a"), "", spColumns, []string{"c", "a"}, "selected by name from schema provider 'sp'",
			nil, []string{"a", "b", "c"}},
		"csv: input_columns selects from the first file's header": {
			"csv", channel("b"), "", nil, []string{"b"}, "selected by name from the first file's header", nil, nil},
		"xlsx: input_columns selects from the first file's header": {
			"xlsx", channel("$A"), "", nil, []string{"a"}, "selected by name from the first file's header", nil, nil},
		"headerless_csv with input_columns": {
			"headerless_csv", channel("a"), `["a"]`, nil, nil, "",
			[]string{"input_channel 'input_row'", "'headerless_csv'", "no header row", "parquet, parquet_select, csv, xlsx"}, nil},
		"headerless_xlsx with input_columns": {
			"headerless_xlsx", channel("a"), "", nil, nil, "", []string{"'headerless_xlsx'"}, nil},
		"parquet: input_columns_json before the schema provider": {
			"parquet", channel(), `["b"]`, spColumns, []string{"b"}, "input_columns_json", nil, nil},
		"csv: input_columns_json": {
			"csv", nil, `["a", "b"]`, nil, []string{"a", "b"}, "input_columns_json", nil, nil},
		"csv: the schema provider's columns": {
			"csv", channel(), "", spColumns, []string{"a", "b", "c"}, "schema provider 'sp'", nil, nil},
		"parquet: none declared": {
			"parquet", channel(), "", nil, nil, "the first file", nil, nil},
	} {
		spec := &SchemaProviderSpec{Key: "sp", FileConfig: FileConfig{Format: c.format}, Columns: c.spColumns}
		sp := NewDefaultSchemaProvider()
		if err := sp.Initialize(nil, spec, nil, false); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		got, source, sel, err := mainInputColumns(c.ic, spec, sp, c.icJson, env)
		if c.refusal != nil {
			if err == nil {
				t.Errorf("%s: columns %v from %s; want a refusal", what, got, source)
				continue
			}
			for _, s := range c.refusal {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("%s: the refusal %q does not say %s", what, err, s)
				}
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, c.want) || !strings.Contains(source, c.wantSource) {
			t.Errorf("%s: columns %v from %q, %v; want %v from %s", what, got, source, err, c.want, c.wantSource)
		}
		bySelection := isSelectedByPosition(c.format) && c.ic != nil && len(c.ic.InputColumns) > 0
		switch {
		case bySelection && (sel == nil || !reflect.DeepEqual(sel.base, c.wantBase) || !reflect.DeepEqual(sel.names, c.want)):
			t.Errorf("%s: input_columns selects %+v; want %v from %v", what, sel, c.want, c.wantBase)
		case !bySelection && sel != nil:
			t.Errorf("%s: input_columns selects %+v; want no selection", what, sel)
		}
	}
}

// input_columns is the main input channel's alone, and names each column once:
// the start and the .pc.json save refuse it elsewhere, and a name that is empty
// or listed twice, under one code.
func TestInputColumnsIsRefusedOffTheMainInputChannel(t *testing.T) {
	const mainInput = `"input_channel": {"type": "input", "name": "input_row", "input_columns": %s}, "apply": []`
	main := func(columns string) string {
		return `{"type": "fan_out", ` + strings.Replace(mainInput, "%s", columns, 1) + `}`
	}
	for what, c := range map[string]struct {
		content string
		refusal []string // nil when valid
	}{
		"the main input channel of conditional_pipes_config": {
			stepsDoc(`{"step_name": "s", "pipes_config": [` + main(`["a", "b"]`) + `]}`), nil},
		"the main input channel of reducing_pipes_config": {
			`{"cluster_config": {}, "reducing_pipes_config": [[` + main(`["a"]`) + `]]}`, nil},
		"pipes_config, which the start writes for the nodes": {
			`{"cluster_config": {}, "pipes_config": [` + main(`["a"]`) + `]}`, nil},
		"an env var": {
			stepsDoc(`{"step_name": "s", "pipes_config": [` + main(`["$COLUMN"]`) + `]}`), nil},
		"a name listed twice": {
			stepsDoc(`{"step_name": "s", "pipes_config": [` + main(`["a", "b", "a"]`) + `]}`),
			[]string{"conditional_pipes_config[0]", "'input_row'", "'a' twice, at [0] and [2]"}},
		"an empty name": {
			stepsDoc(`{"step_name": "s", "pipes_config": [` + main(`["a", " "]`) + `]}`),
			[]string{"'input_row'", "input_columns[1] is empty"}},
		"a stage channel": {
			stepsDoc(plainStep, `{"step_name": "t", "pipes_config": [{"type": "fan_out",
			  "input_channel": {"type": "stage", "name": "in", "read_step_id": "s", "input_columns": ["a"]}, "apply": []}]}`),
			[]string{"conditional_pipes_config[1]", "pipe 0", "'in'", "main input channel only"}},
		"a channel of type input on a later step": {
			stepsDoc(plainStep, `{"step_name": "t", "pipes_config": [`+main(`["a"]`)+`]}`),
			[]string{"conditional_pipes_config[1]", "'input_row'"}},
		"a channel of type input on the second step of reducing_pipes_config": {
			`{"cluster_config": {}, "reducing_pipes_config": [[` + main(`["a"]`) + `], [` + main(`["a"]`) + `]]}`,
			[]string{"reducing_pipes_config[1]"}},
		"a memory channel on the first step's second pipe": {
			stepsDoc(`{"step_name": "s", "pipes_config": [` + main(`["a"]`) + `, {"type": "fan_out",
			  "input_channel": {"name": "o", "input_columns": ["a"]}, "apply": []}]}`),
			[]string{"conditional_pipes_config[0]", "pipe 1", "'o'"}},
		"a merge channel": {
			stepsDoc(plainStep, mergeOf(`{"name": "m", "read_step_id": "b", "input_columns": ["a"]}`)),
			[]string{"conditional_pipes_config[1]", "'m'"}},
	} {
		var cfg ComputePipesConfig
		if err := json.Unmarshal([]byte(c.content), &cfg); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		err := (&CpipesStartup{}).ValidatePipeSpecConfig(&cfg, nil)
		errs := wsvalidate.ErrorsOnly(ValidateConfigDocument(c.content))
		if c.refusal == nil {
			if err != nil || len(errs) > 0 {
				t.Errorf("%s: the start refuses it: %v, the save errors: %+v; want neither", what, err, errs)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: the start does not refuse it", what)
			continue
		}
		for _, s := range c.refusal {
			if !strings.Contains(err.Error(), s) {
				t.Errorf("%s: the refusal %q does not say %s", what, err, s)
			}
		}
		if len(errs) != 1 || errs[0].Code != "cpipes_config_input_columns" {
			t.Errorf("%s: the save errors %+v, want one cpipes_config_input_columns", what, errs)
		}
	}
}

// The columns input_columns names are read as input_columns_json's are: by name
// from the parquet file, in the order given, and a name the file lacks fails
// the read naming the column.
func TestInputColumnsReadAParquetFileAsInputColumnsJsonDoes(t *testing.T) {
	path := nestedParquetFile(t)
	spec := &SchemaProviderSpec{Key: "sp", FileConfig: FileConfig{Format: "parquet"}}
	sp := NewDefaultSchemaProvider()
	if err := sp.Initialize(nil, spec, nil, false); err != nil {
		t.Fatal(err)
	}
	read := func(ic *InputChannelConfig, icJson string) ([][]any, error) {
		columns, _, _, err := mainInputColumns(ic, spec, sp, icJson, nil)
		if err != nil {
			t.Fatal(err)
		}
		return readParquetColumns(t, path, columns, nil)
	}
	fromChannel, err1 := read(&InputChannelConfig{Name: "input_row", Type: "input",
		InputColumns: []string{"amount", "name"}}, `["id"]`)
	fromJson, err2 := read(nil, `["amount", "name"]`)
	if err1 != nil || err2 != nil || !reflect.DeepEqual(fromChannel, fromJson) ||
		!reflect.DeepEqual(fromChannel, [][]any{{"100", "Ann"}, {"200", "Bob"}}) {
		t.Errorf("input_columns read %v, %v; input_columns_json read %v, %v", fromChannel, err1, fromJson, err2)
	}
	_, err1 = read(&InputChannelConfig{Name: "input_row", Type: "input", InputColumns: []string{"name", "zzz"}}, "")
	_, err2 = read(nil, `["name", "zzz"]`)
	if err1 == nil || err2 == nil || err1.Error() != err2.Error() || !strings.Contains(err1.Error(), "column zzz is not found") {
		t.Errorf("a missing column: input_columns gives %v, input_columns_json %v; want the same refusal", err1, err2)
	}
}
