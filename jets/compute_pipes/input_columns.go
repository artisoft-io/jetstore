package compute_pipes

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/artisoft-io/jetstore/jets/schema"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The main input's columns (CpipesStartup.InputColumns), and the input_columns
// a pipeline configuration may set on its main input channel. Added 2026-12-13.
//
// The sharding start takes the main input's columns from the first of:
//
//  1. the fixed_width column positions (source_config.input_columns_positions_csv,
//     or the schema provider's columns), for a fixed_width file;
//  2. the main input channel's input_columns, the columns the pipeline retains
//     from the file, by name;
//  3. source_config.input_columns_json;
//  4. the schema provider's columns;
//  5. none: the sharding start reads them from the first file (a csv or xlsx
//     header), or the parquet read takes them from the first file's schema.
//
// input_columns names columns to retain, by name, in the order listed.
//
// For parquet and parquet_select the parquet reader selects each column by its
// name in the file, so a subset in any order reads as the same columns of a
// whole read. That is also what input_columns_json means for a parquet file.
//
// For csv and xlsx, files with a header row, read by position (added
// 2026-12-13), input_columns selects by name from the columns the main input
// would have without it, sources 3 to 5 above: input_columns_json, else the
// schema provider's columns, else the first file's header, made unique as the
// run makes them (a second a is a_2). Each name is resolved to its position in
// the file at the sharding start, through the schema provider's
// reorder_columns_on_read when one is set, and the positions are given to the
// reader as the main input's reorder_columns_on_read
// (selectInputColumnsByName), which takes each listed column's field and drops
// the rest. So a column input_columns retains holds the values the same run
// without input_columns gives that name: discard_file_headers,
// drop_excedent_headers, reorder_columns_on_read and variable_fields_per_record
// keep their meaning, every byte range of a file is read at the same positions
// (the header is on the first range only), and every file of the run at the
// positions of its first, as without input_columns. A name those columns lack is
// refused at the start, naming it. enforce_row_min_length and
// enforce_row_max_length compare a row's length to the columns the read keeps,
// which input_columns changes, so they are refused with it.
//
// headerless_csv and headerless_xlsx have no header, and fixed_width reads every
// column of its layout: input_columns is refused for them.
//
// Each element accepts env vars (utils.ReplaceEnvVars), substituted at the start
// with the run's env, and the result is checked again: no empty name, no name
// twice. A name a parquet file does not have fails the parquet read as one from
// input_columns_json does, naming the column.

// mainInputColumnsFormats are the main input formats input_columns applies to.
var mainInputColumnsFormats = []string{"parquet", "parquet_select", "csv", "xlsx"}

// isSelectedByPosition reports whether input_columns on a main input of the
// format is resolved to positions in the file (csv, xlsx).
func isSelectedByPosition(format string) bool {
	return format == "csv" || format == "xlsx"
}

// resolveMainInputColumns sets the main input's columns from the first source
// above that has them, and logs which one. spec is the main input's schema
// provider, already merged with the source configuration, and inputColumnsJson
// is source_config.input_columns_json.
func (cpss *CpipesStartup) resolveMainInputColumns(dbpool *pgxpool.Pool, spec *SchemaProviderSpec,
	inputColumnsJson string) error {
	// Need to initialize the schema provider to get the column info
	sp := NewDefaultSchemaProvider()
	err := sp.Initialize(dbpool, spec, nil, cpss.CpConfig.ClusterConfig.IsDebugMode)
	if err != nil {
		return fmt.Errorf("while initializing schema provider to get fixed_width headers: %s", err)
	}
	columns, source, selection, err := mainInputColumns(cpss.CpConfig.MainInputChannel(), spec, sp,
		inputColumnsJson, cpss.EnvSettings)
	if err != nil {
		return err
	}
	cpss.InputColumns = columns
	cpss.inputColumnsSelection = selection
	log.Printf("main input columns (format '%s'): %d from %s", spec.Format, len(columns), source)
	return nil
}

// mainInputColumns returns the main input's columns and the source they are taken
// from, in the order of the sources above, and for input_columns on a csv or xlsx
// main input, what it selects from. ic is the main input channel, spec and sp its
// schema provider, and env the run's env.
func mainInputColumns(ic *InputChannelConfig, spec *SchemaProviderSpec, sp SchemaProvider,
	inputColumnsJson string, env map[string]any) ([]string, string, *inputColumnsSelection, error) {
	var columns []string
	var source string
	var selection *inputColumnsSelection
	switch {
	case spec.Format == "fixed_width":
		if ic != nil && len(ic.InputColumns) > 0 {
			return nil, "", nil, fmt.Errorf("configuration error: input_channel '%s' sets input_columns, and the main "+
				"input's format is fixed_width, whose layout is read whole: input_columns applies to the formats %s",
				ic.Name, strings.Join(mainInputColumnsFormats, ", "))
		}
		columns, _ = sp.FixedWidthFileHeaders()
		source = "the fixed_width column positions"
	case ic != nil && len(ic.InputColumns) > 0:
		if !isMainInputColumnsFormat(spec.Format) {
			return nil, "", nil, fmt.Errorf("configuration error: input_channel '%s' sets input_columns, and the main "+
				"input's format is '%s', which has no header row to name its columns: input_columns retains columns by "+
				"name, which applies to the formats %s only (for '%s', source_config.input_columns_json names the "+
				"file's columns by position)", ic.Name, spec.Format, strings.Join(mainInputColumnsFormats, ", "),
				spec.Format)
		}
		columns = make([]string, len(ic.InputColumns))
		for i, c := range ic.InputColumns {
			columns[i] = utils.ReplaceEnvVars(c, env)
		}
		if err := checkInputColumnNames(columns); err != nil {
			return nil, "", nil, fmt.Errorf("configuration error: input_channel '%s', input_columns with the run's env "+
				"substituted: %v", ic.Name, err)
		}
		source = fmt.Sprintf("input_channel '%s' input_columns", ic.Name)
		if isSelectedByPosition(spec.Format) {
			var err error
			selection, err = newInputColumnsSelection(ic.Name, columns, spec, sp, inputColumnsJson)
			if err != nil {
				return nil, "", nil, err
			}
			source += ", selected by name from " + selection.baseSource
		}
	case len(inputColumnsJson) > 0:
		// Get the input columns info
		if err := json.Unmarshal([]byte(inputColumnsJson), &columns); err != nil {
			return nil, "", nil, fmt.Errorf("while unmarshaling input_columns_json: %s", err)
		}
		source = "source_config input_columns_json"
	case len(spec.Columns) > 0:
		// Get the input columns from the schema provider
		columns = sp.ColumnNames()
		source = fmt.Sprintf("schema provider '%s' columns", spec.Key)
	default:
		source = "none declared: the first file"
	}
	return columns, source, selection, nil
}

// isMainInputColumnsFormat reports whether input_columns applies to a main input
// of the format.
func isMainInputColumnsFormat(format string) bool {
	for _, f := range mainInputColumnsFormats {
		if format == f {
			return true
		}
	}
	return false
}

// inputColumnsSelection is input_columns on a csv or xlsx main input: the names
// it retains (names, the env substituted), and the columns it selects them from,
// the main input's columns without it (base), with where they come from. base is
// nil until the sharding start reads the first file's header (takeFileHeader).
type inputColumnsSelection struct {
	channel    string
	names      []string
	base       []string
	baseSource string
}

// newInputColumnsSelection returns what input_columns, names, selects from on a
// csv or xlsx main input: input_columns_json, else the schema provider's
// columns, else the first file's header, read later. It refuses
// enforce_row_min_length and enforce_row_max_length (see above).
func newInputColumnsSelection(channel string, names []string, spec *SchemaProviderSpec, sp SchemaProvider,
	inputColumnsJson string) (*inputColumnsSelection, error) {
	if spec.EnforceRowMinLength || spec.EnforceRowMaxLength {
		return nil, fmt.Errorf("configuration error: input_channel '%s' sets input_columns, and the main input sets "+
			"enforce_row_min_length or enforce_row_max_length: those compare a row's length to the columns the read "+
			"keeps, which input_columns changes on a %s file; remove one or the other", channel, spec.Format)
	}
	sel := &inputColumnsSelection{channel: channel, names: names}
	switch {
	case len(inputColumnsJson) > 0:
		if err := json.Unmarshal([]byte(inputColumnsJson), &sel.base); err != nil {
			return nil, fmt.Errorf("while unmarshaling input_columns_json: %s", err)
		}
		sel.baseSource = "source_config input_columns_json"
	case len(spec.Columns) > 0:
		sel.base = sp.ColumnNames()
		sel.baseSource = fmt.Sprintf("schema provider '%s' columns", spec.Key)
	default:
		sel.baseSource = "the first file's header"
	}
	return sel, nil
}

// needsFileHeader reports whether the sharding start reads the first file's
// header of a csv or xlsx main input: for its columns, when none are declared,
// or for what input_columns selects from.
func (cpss *CpipesStartup) needsFileHeader() bool {
	return len(cpss.InputColumns) == 0 || (cpss.inputColumnsSelection != nil && cpss.inputColumnsSelection.base == nil)
}

// takeFileHeader takes the first file's header: what input_columns selects from, or else the columns.
func (cpss *CpipesStartup) takeFileHeader(headers []string, fileKey string) {
	cpss.firstFile = &mainInputFirstFile{header: append([]string(nil), headers...), key: fileKey}
	if sel := cpss.inputColumnsSelection; sel != nil && sel.base == nil {
		sel.base = headers
		sel.baseSource = fmt.Sprintf("the header of the first file, '%s'", fileKey)
		return
	}
	cpss.InputColumns = headers
}

// selectInputColumnsByName gives a csv or xlsx main input's reader the position
// in the file of each column input_columns retains, as the main input's
// reorder_columns_on_read, on its schema provider sp, which the nodes read, and
// on its input channel ic. A reorder the schema provider already had is applied
// first (filePositions) and replaced. When the first file gave no header, the
// selection is from the schema provider's headers, as the main input's columns
// are without input_columns. Nothing is done without input_columns.
func (cpss *CpipesStartup) selectInputColumnsByName(sp *SchemaProviderSpec, ic *InputChannelConfig) error {
	sel := cpss.inputColumnsSelection
	if sel == nil {
		return nil
	}
	if sel.base == nil && len(sp.Headers) > 0 {
		// As without input_columns: the schema provider's headers when the file gave none
		sel.base = sp.Headers
		sel.baseSource = fmt.Sprintf("schema provider '%s' headers", sp.Key)
	}
	if sel.base == nil {
		return fmt.Errorf("configuration error: input_channel '%s' sets input_columns, and no header was read from "+
			"the main input's first file to select them from (format '%s')", sel.channel, sp.Format)
	}
	positions, err := sel.filePositions(sp.ReorderColumnsOnRead)
	if err != nil {
		return err
	}
	log.Printf("input_channel '%s' input_columns %v selected from %s, at the file positions %v (reorder_columns_on_read "+
		"was %v)", sel.channel, sel.names, sel.baseSource, positions, sp.ReorderColumnsOnRead)
	sp.ReorderColumnsOnRead = positions
	ic.ReorderColumnsOnRead = positions
	return nil
}

// filePositions returns the position in the file of each name the selection
// retains: its position among the base columns made unique as the run makes them
// (schema.NewHeadersUniquefied, a second a is a_2), through reorder, when one is
// set, which gives each base column its position in the file. A byte order mark
// before the first column's name is not part of it. A name the base columns do
// not have, or have twice once made unique, is refused, with every such name.
func (sel *inputColumnsSelection) filePositions(reorder []int) ([]int, error) {
	if len(reorder) > 0 && len(reorder) != len(sel.base) {
		return nil, fmt.Errorf("configuration error: input_channel '%s' sets input_columns, and the main input's "+
			"reorder_columns_on_read has %d positions for its %d columns (%s)", sel.channel, len(reorder),
			len(sel.base), sel.baseSource)
	}
	base := append([]string(nil), sel.base...)
	if len(base) > 0 {
		base[0] = strings.TrimPrefix(base[0], "\ufeff")
	}
	unique := schema.NewHeadersUniquefied(base).UniqueHeaders
	at := make(map[string][]int, len(unique))
	for i, c := range unique {
		at[c] = append(at[c], i)
	}
	positions := make([]int, len(sel.names))
	var missing []string
	for j, name := range sel.names {
		switch idx := at[name]; len(idx) {
		case 0:
			m := fmt.Sprintf("'%s'", name)
			for _, c := range unique {
				if strings.EqualFold(strings.TrimSpace(c), strings.TrimSpace(name)) {
					m += fmt.Sprintf(" (there is a '%s': names match exactly)", c)
					break
				}
			}
			missing = append(missing, m)
		case 1:
			positions[j] = idx[0]
			if len(reorder) > 0 {
				positions[j] = reorder[idx[0]]
			}
		default:
			return nil, fmt.Errorf("configuration error: input_channel '%s' input_columns names '%s', which the main "+
				"input's columns (%s) give to the columns at positions %v once made unique", sel.channel, name,
				sel.baseSource, idx)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("configuration error: input_channel '%s' input_columns: column %s is not found in "+
			"the main input's columns (%s)", sel.channel, strings.Join(missing, ", column "), sel.baseSource)
	}
	return positions, nil
}

// checkInputColumnNames refuses an empty name, or one listed twice.
func checkInputColumnNames(columns []string) error {
	seen := make(map[string]int, len(columns))
	for i, c := range columns {
		if strings.TrimSpace(c) == "" {
			return fmt.Errorf("input_columns[%d] is empty", i)
		}
		if j, ok := seen[c]; ok {
			return fmt.Errorf("input_columns names '%s' twice, at [%d] and [%d]", c, j, i)
		}
		seen[c] = i
	}
	return nil
}

// validateInputColumns refuses input_columns on any input channel but the main
// input channel (the first pipe's of the first step, reducing_pipes_config's or
// conditional_pipes_config's, of type input), which is the only one read for the
// main input's columns, and refuses an empty name or a name listed twice, as
// authored. The sharding start reads the main input channel through
// ComputePipesConfig.MainInputChannel. It reads the document only: it is one of the checks the start and
// the .pc.json save both make (configDocumentChecks). The format, and the names
// once the run's env is substituted, are checked at the start
// (mainInputColumns).
func validateInputColumns(cpConfig *ComputePipesConfig) error {
	type stepOf struct {
		name  string
		pipes []PipeSpec
		main  bool // its first pipe's input channel is the main input channel
	}
	// pipes_config is not authored: the start writes the step a node runs there,
	// the main input channel's input_columns included, so it is not checked.
	var steps []stepOf
	for i := range cpConfig.ReducingPipesConfig {
		steps = append(steps, stepOf{fmt.Sprintf("reducing_pipes_config[%d]", i), cpConfig.ReducingPipesConfig[i], i == 0})
	}
	for i := range cpConfig.ConditionalPipesConfig {
		steps = append(steps, stepOf{fmt.Sprintf("conditional_pipes_config[%d]", i),
			cpConfig.ConditionalPipesConfig[i].PipesConfig, i == 0 && len(cpConfig.ReducingPipesConfig) == 0})
	}
	for _, step := range steps {
		for i := range step.pipes {
			channels := []*InputChannelConfig{&step.pipes[i].InputChannel}
			for j := range step.pipes[i].InputChannel.MergeChannels {
				channels = append(channels, &step.pipes[i].InputChannel.MergeChannels[j])
			}
			for j, ic := range channels {
				if len(ic.InputColumns) == 0 {
					continue
				}
				if !step.main || i != 0 || j != 0 || ic.Type != "input" {
					return fmt.Errorf("configuration error: %s, pipe %d: channel '%s' sets input_columns, which "+
						"applies to the main input channel only: the input_channel of type input of the first "+
						"step's first pipe", step.name, i, ic.Name)
				}
				if err := checkInputColumnNames(ic.InputColumns); err != nil {
					return fmt.Errorf("configuration error: %s, input_channel '%s': %v", step.name, ic.Name, err)
				}
			}
		}
	}
	return nil
}
