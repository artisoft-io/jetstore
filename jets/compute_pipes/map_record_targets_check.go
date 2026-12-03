package compute_pipes

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/jackc/pgx/v5/pgxpool"
)

// # Refusing a map_record step whose mapping writes to a column its channel lacks
//
// A map_record step with map_record_config.file_mapping_table_name takes its
// mapping from jetsapi.process_mapping, one row per target column
// (data_property). Each row becomes a column evaluator when a node builds the
// step (NewMapRecordTransformationPipe), and BuildMapTCEvaluator fails when the
// target is not a column of the step's output channel. That failure came late
// and one column at a time: the step's nodes started, each failed on the first
// such row, and a run that fixed that column failed on the next.
//
// The case is common with an output channel that names a class_name: its columns
// are the class's domain properties plus the channel spec's own columns list, so
// a mapped property that is not a property of the class (a tmp: property, say)
// must be listed in columns by hand.
//
// So the start of each step (sharding and reducing), after ValidatePipeSpecConfig
// has resolved the output channels' spec names, reads the targets of every
// map_record step's mapping table and refuses the step when any target is not a
// column of the output channel's spec, naming them all, sorted.
//
// A save of the .pc.json cannot make this check: the mapping lives in the
// database, not in the file.
//
// The check refuses nothing the step would accept. BuildMapTCEvaluator looks
// every mapping row's target up in the output channel's columns and fails the
// step when it is absent; it exempts no row, not an empty target nor one with no
// input column. What the check leaves to the node, rather than guess at:
//   - a channel spec with same_columns_as_input or has_dynamic_columns, whose
//     columns are settled on the node;
//   - an output channel whose spec is not found (the node reports it);
//   - a mapping table name that is empty once env vars are substituted, or a
//     table with no rows (the node reports no mapping items);
//   - a start with no database connection.
//
// The targets are read with their own query rather than through GetInputMapping,
// whose cache lives as long as the process: a warm start function would
// otherwise keep refusing a mapping the user had since corrected.

// mappingTargetsQuery reads the distinct target columns of a mapping table.
const mappingTargetsQuery = `SELECT DISTINCT data_property FROM jetsapi.process_mapping WHERE table_name = $1`

// validateMapRecordTargets is checkMapRecordTargets reading the mapping tables
// from dbpool. With no database connection it checks nothing.
func validateMapRecordTargets(ctx context.Context, dbpool *pgxpool.Pool, cpConfig *ComputePipesConfig,
	pipeConfig []PipeSpec, env map[string]any, stepId int) error {
	if dbpool == nil {
		return nil
	}
	loadTargets := func(table string) ([]string, error) {
		rows, err := dbpool.Query(ctx, mappingTargetsQuery, table)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var targets []string
		for rows.Next() {
			var target string
			if err := rows.Scan(&target); err != nil {
				return nil, err
			}
			targets = append(targets, target)
		}
		return targets, rows.Err()
	}
	return checkMapRecordTargets(cpConfig, pipeConfig, env, stepId, loadTargets)
}

// checkMapRecordTargets refuses the step stepId when a map_record step's mapping
// table, read by loadTargets, has a target column that is not a column of the
// step's output channel spec. It names every such column of every map_record
// step of the step in one error. See the notes above for what it leaves to the
// node.
func checkMapRecordTargets(cpConfig *ComputePipesConfig, pipeConfig []PipeSpec, env map[string]any,
	stepId int, loadTargets func(table string) ([]string, error)) error {
	var problems []string
	for i := range pipeConfig {
		for j := range pipeConfig[i].Apply {
			spec := &pipeConfig[i].Apply[j]
			if spec.Type != "map_record" || spec.MapRecordConfig == nil ||
				len(spec.MapRecordConfig.FileMappingTableName) == 0 {
				continue
			}
			table := utils.ReplaceEnvVars(spec.MapRecordConfig.FileMappingTableName, env)
			if len(table) == 0 {
				continue
			}
			outCh := &spec.OutputChannel
			chSpec := cpConfig.GetChannelSpec(outCh.SpecName)
			if chSpec == nil || chSpec.SameColumnsAsInput || chSpec.HasDynamicColumns {
				continue
			}
			targets, err := loadTargets(table)
			if err != nil {
				return fmt.Errorf("while reading the mapping table '%s' of the map_record step writing to output channel '%s': %v",
					table, outCh.Name, err)
			}
			missing := missingMappingTargets(targets, chSpec.Columns)
			if len(missing) > 0 {
				problems = append(problems, fmt.Sprintf(
					"map_record writing to output channel '%s' (channel spec '%s'): %d target column(s) of mapping table '%s' are not columns of the channel: %s",
					outCh.Name, outCh.SpecName, len(missing), table, strings.Join(missing, ", ")))
			}
		}
	}
	if len(problems) == 0 {
		return nil
	}
	step := fmt.Sprintf("step %d", stepId)
	if name := cpConfig.GetStepName(stepId); len(name) > 0 {
		step = fmt.Sprintf("step %d (%s)", stepId, name)
	}
	return fmt.Errorf("configuration error: %s: %s. A channel spec with class_name has the class's properties "+
		"and the columns it lists: list each of these in the channel spec's columns, or remove its mapping row",
		step, strings.Join(problems, "; "))
}

// missingMappingTargets returns the targets that are not in columns, sorted and
// without duplicates.
func missingMappingTargets(targets, columns []string) []string {
	have := make(map[string]bool, len(columns))
	for _, c := range columns {
		have[c] = true
	}
	var missing []string
	for _, t := range targets {
		if !have[t] {
			missing = append(missing, t)
		}
	}
	slices.Sort(missing)
	return slices.Compact(missing)
}
