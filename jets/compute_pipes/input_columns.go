package compute_pipes

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"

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
// input_columns names columns to retain, and a read that retains columns by name
// exists for parquet only: the parquet reader selects each column by its name in
// the file, so a subset in any order reads as the same columns of a whole read.
// That is also what input_columns_json means for a parquet file. For the text
// formats (csv, headerless_csv) and xlsx, input_columns_json names the file's
// columns by position: the first name is the file's first column, whatever its
// header says. A list of columns to retain would be read there as the file's
// first columns, each under another column's name, so input_columns is refused
// for them rather than given that meaning. fixed_width reads every column of its
// layout, so it is refused there too.
//
// Each element accepts env vars (utils.ReplaceEnvVars), substituted at the start
// with the run's env, and the result is checked again: no empty name, no name
// twice. A name the file does not have fails the parquet read as one from
// input_columns_json does, naming the column.

// mainInputColumnsFormats are the main input formats input_columns applies to.
var mainInputColumnsFormats = []string{"parquet", "parquet_select"}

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
	columns, source, err := mainInputColumns(cpss.CpConfig.MainInputChannel(), spec, sp, inputColumnsJson,
		cpss.EnvSettings)
	if err != nil {
		return err
	}
	cpss.InputColumns = columns
	log.Printf("main input columns (format '%s'): %d from %s", spec.Format, len(columns), source)
	return nil
}

// mainInputColumns returns the main input's columns and the source they are taken
// from, in the order of the sources above. ic is the main input channel, spec and
// sp its schema provider, and env the run's env.
func mainInputColumns(ic *InputChannelConfig, spec *SchemaProviderSpec, sp SchemaProvider,
	inputColumnsJson string, env map[string]any) ([]string, string, error) {
	var columns []string
	var source string
	switch {
	case spec.Format == "fixed_width":
		if ic != nil && len(ic.InputColumns) > 0 {
			return nil, "", fmt.Errorf("configuration error: input_channel '%s' sets input_columns, and the main "+
				"input's format is fixed_width, whose layout is read whole: input_columns applies to the formats %s",
				ic.Name, strings.Join(mainInputColumnsFormats, ", "))
		}
		columns, _ = sp.FixedWidthFileHeaders()
		source = "the fixed_width column positions"
	case ic != nil && len(ic.InputColumns) > 0:
		if !isMainInputColumnsFormat(spec.Format) {
			return nil, "", fmt.Errorf("configuration error: input_channel '%s' sets input_columns, and the main "+
				"input's format is '%s', which is read by position: input_columns retains columns by name, which "+
				"applies to the formats %s only (for '%s', source_config.input_columns_json names the file's columns "+
				"by position)", ic.Name, spec.Format, strings.Join(mainInputColumnsFormats, ", "), spec.Format)
		}
		columns = make([]string, len(ic.InputColumns))
		for i, c := range ic.InputColumns {
			columns[i] = utils.ReplaceEnvVars(c, env)
		}
		if err := checkInputColumnNames(columns); err != nil {
			return nil, "", fmt.Errorf("configuration error: input_channel '%s', input_columns with the run's env "+
				"substituted: %v", ic.Name, err)
		}
		source = fmt.Sprintf("input_channel '%s' input_columns", ic.Name)
	case len(inputColumnsJson) > 0:
		// Get the input columns info
		if err := json.Unmarshal([]byte(inputColumnsJson), &columns); err != nil {
			return nil, "", fmt.Errorf("while unmarshaling input_columns_json: %s", err)
		}
		source = "source_config input_columns_json"
	case len(spec.Columns) > 0:
		// Get the input columns from the schema provider
		columns = sp.ColumnNames()
		source = fmt.Sprintf("schema provider '%s' columns", spec.Key)
	default:
		source = "none declared: the first file"
	}
	return columns, source, nil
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
