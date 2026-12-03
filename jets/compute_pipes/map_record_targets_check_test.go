package compute_pipes

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// mapRecordTargetsConfig is a step with one map_record writing to output channel
// claim_out of channel spec ex_claim, whose columns stand for a class_name
// channel's expanded columns plus one listed tmp: property.
func mapRecordTargetsConfig() (*ComputePipesConfig, []PipeSpec) {
	cpConfig := &ComputePipesConfig{
		Channels: []ChannelSpec{{
			Name:      "ex_claim",
			ClassName: "ex:Claim",
			Columns:   []string{"jets:key", "rdf:type", "ex:claim_number", "ex:service_date", "tmp:Listed_Id"},
		}},
		ConditionalPipesConfig: []ConditionalPipeSpec{{StepName: "map_claim"}},
	}
	pipeConfig := []PipeSpec{{
		Type:         "fan_out",
		InputChannel: InputChannelConfig{Name: "input_row"},
		Apply: []TransformationSpec{{
			Type:            "map_record",
			MapRecordConfig: &MapRecordSpec{FileMappingTableName: "${TABLE_NAME}"},
			OutputChannel:   OutputChannelConfig{Name: "claim_out", SpecName: "ex_claim"},
		}},
	}}
	return cpConfig, pipeConfig
}

func mapRecordTargetsEnv() map[string]any {
	return map[string]any{"${TABLE_NAME}": "ex_client_Claim"}
}

// staticTargets is a loadTargets returning targets for table and failing for any
// other table, so a test also checks the env substitution of the table name.
func staticTargets(t *testing.T, table string, targets []string) func(string) ([]string, error) {
	return func(name string) ([]string, error) {
		if name != table {
			t.Fatalf("mapping table read is '%s', expecting '%s'", name, table)
		}
		return targets, nil
	}
}

// Two targets missing from the channel make one error naming both, sorted, with
// the step and the output channel; a duplicate target is named once.
func TestCheckMapRecordTargetsNamesEveryMissingTarget(t *testing.T) {
	cpConfig, pipeConfig := mapRecordTargetsConfig()
	targets := []string{"ex:claim_number", "tmp:Some_Id", "ex:service_date", "tmp:Other_Id", "tmp:Some_Id", "tmp:Listed_Id"}
	err := checkMapRecordTargets(cpConfig, pipeConfig, mapRecordTargetsEnv(), 0,
		staticTargets(t, "ex_client_Claim", targets))
	if err == nil {
		t.Fatal("expecting the step to be refused, got no error")
	}
	msg := err.Error()
	for _, want := range []string{
		"configuration error: step 0 (map_claim)",
		"output channel 'claim_out' (channel spec 'ex_claim')",
		"2 target column(s) of mapping table 'ex_client_Claim'",
		"are not columns of the channel: tmp:Other_Id, tmp:Some_Id.",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("error does not contain %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "tmp:Listed_Id") || strings.Contains(msg, "ex:claim_number") {
		t.Errorf("error names a target the channel has:\n%s", msg)
	}
}

// A mapping whose every target is a column of the channel passes.
func TestCheckMapRecordTargetsAcceptsAValidMapping(t *testing.T) {
	cpConfig, pipeConfig := mapRecordTargetsConfig()
	targets := []string{"ex:claim_number", "ex:service_date", "tmp:Listed_Id", "rdf:type"}
	err := checkMapRecordTargets(cpConfig, pipeConfig, mapRecordTargetsEnv(), 0,
		staticTargets(t, "ex_client_Claim", targets))
	if err != nil {
		t.Fatalf("expecting a valid mapping to pass, got: %v", err)
	}
}

// Every map_record of the step is checked before the step is refused, so two
// faulty steps are named in one error.
func TestCheckMapRecordTargetsReportsEveryMapRecordOfTheStep(t *testing.T) {
	cpConfig, pipeConfig := mapRecordTargetsConfig()
	cpConfig.Channels = append(cpConfig.Channels, ChannelSpec{Name: "ex_member", Columns: []string{"ex:member_id"}})
	pipeConfig[0].Apply = append(pipeConfig[0].Apply, TransformationSpec{
		Type:            "map_record",
		MapRecordConfig: &MapRecordSpec{FileMappingTableName: "ex_client_Member"},
		OutputChannel:   OutputChannelConfig{Name: "member_out", SpecName: "ex_member"},
	})
	load := func(table string) ([]string, error) {
		if table == "ex_client_Member" {
			return []string{"ex:member_id", "tmp:Member_Note"}, nil
		}
		return []string{"tmp:Some_Id"}, nil
	}
	err := checkMapRecordTargets(cpConfig, pipeConfig, mapRecordTargetsEnv(), 0, load)
	if err == nil {
		t.Fatal("expecting the step to be refused, got no error")
	}
	for _, want := range []string{"'claim_out'", ": tmp:Some_Id", "'member_out'", ": tmp:Member_Note"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not contain %q:\n%s", want, err)
		}
	}
}

// What the check leaves to the node: it reads no mapping table for these, and
// refuses nothing.
func TestCheckMapRecordTargetsLeavesToTheNode(t *testing.T) {
	failLoad := func(table string) ([]string, error) {
		t.Fatalf("mapping table '%s' read for a step the check leaves to the node", table)
		return nil, nil
	}
	cases := map[string]func(cp *ComputePipesConfig, pc []PipeSpec) map[string]any{
		"same_columns_as_input": func(cp *ComputePipesConfig, pc []PipeSpec) map[string]any {
			cp.Channels[0].SameColumnsAsInput = true
			return mapRecordTargetsEnv()
		},
		"has_dynamic_columns": func(cp *ComputePipesConfig, pc []PipeSpec) map[string]any {
			cp.Channels[0].HasDynamicColumns = true
			return mapRecordTargetsEnv()
		},
		"unknown channel spec": func(cp *ComputePipesConfig, pc []PipeSpec) map[string]any {
			pc[0].Apply[0].OutputChannel.SpecName = "no_such_spec"
			return mapRecordTargetsEnv()
		},
		"no mapping table": func(cp *ComputePipesConfig, pc []PipeSpec) map[string]any {
			pc[0].Apply[0].MapRecordConfig.FileMappingTableName = ""
			return mapRecordTargetsEnv()
		},
		"table name empty once substituted": func(cp *ComputePipesConfig, pc []PipeSpec) map[string]any {
			return map[string]any{"${TABLE_NAME}": ""}
		},
		"no map_record_config": func(cp *ComputePipesConfig, pc []PipeSpec) map[string]any {
			pc[0].Apply[0].MapRecordConfig = nil
			return mapRecordTargetsEnv()
		},
		"another operator": func(cp *ComputePipesConfig, pc []PipeSpec) map[string]any {
			pc[0].Apply[0].Type = "partition_writer"
			return mapRecordTargetsEnv()
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			cpConfig, pipeConfig := mapRecordTargetsConfig()
			env := setup(cpConfig, pipeConfig)
			if err := checkMapRecordTargets(cpConfig, pipeConfig, env, 0, failLoad); err != nil {
				t.Fatalf("expecting no refusal, got: %v", err)
			}
		})
	}
}

// A table with no rows is not refused here: the node reports it as having no
// mapping items, as before.
func TestCheckMapRecordTargetsEmptyTable(t *testing.T) {
	cpConfig, pipeConfig := mapRecordTargetsConfig()
	err := checkMapRecordTargets(cpConfig, pipeConfig, mapRecordTargetsEnv(), 0,
		staticTargets(t, "ex_client_Claim", nil))
	if err != nil {
		t.Fatalf("expecting no refusal, got: %v", err)
	}
}

// A failed read of the mapping table fails the start, naming the table.
func TestCheckMapRecordTargetsReadError(t *testing.T) {
	cpConfig, pipeConfig := mapRecordTargetsConfig()
	err := checkMapRecordTargets(cpConfig, pipeConfig, mapRecordTargetsEnv(), 0,
		func(string) ([]string, error) { return nil, errors.New("connection refused") })
	if err == nil || !strings.Contains(err.Error(), "mapping table 'ex_client_Claim'") ||
		!strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("expecting a read error naming the table, got: %v", err)
	}
}

// The check and BuildMapTCEvaluator agree on each target: the evaluator fails on
// exactly the targets the check names, so the check refuses nothing a node would
// build.
func TestCheckMapRecordTargetsAgreesWithBuildMapTCEvaluator(t *testing.T) {
	cpConfig, pipeConfig := mapRecordTargetsConfig()
	chSpec := cpConfig.GetChannelSpec("ex_claim")
	outColumns := make(map[string]int)
	for i, c := range chSpec.Columns {
		outColumns[c] = i
	}
	inColumns := map[string]int{"CLAIM_NO": 0}
	source := &InputChannel{Name: "input_row", Columns: &inColumns, Config: &ChannelSpec{Name: "input_row"}}
	outCh := &OutputChannel{Name: "claim_out", Columns: &outColumns, Config: chSpec}
	builder := &BuilderContext{}
	for _, target := range []string{"ex:claim_number", "tmp:Listed_Id", "tmp:Some_Id", "", "jets:key"} {
		for _, input := range []string{"CLAIM_NO", ""} {
			expr := input
			_, buildErr := builder.BuildMapTCEvaluator(source, outCh, &TransformationColumnSpec{
				Name: target, Type: "map", Expr: &expr, MapExpr: &MapExpression{RdfType: "text"},
			})
			checkErr := checkMapRecordTargets(cpConfig, pipeConfig, mapRecordTargetsEnv(), 0,
				staticTargets(t, "ex_client_Claim", []string{target}))
			if (buildErr != nil) != (checkErr != nil) {
				t.Errorf("target %q, input %q: BuildMapTCEvaluator error %v, check error %v", target, input, buildErr, checkErr)
			}
		}
	}
}

// Against a database, when JETS_TEST_DSN names one: the targets are read from
// jetsapi.process_mapping by table name.
func TestValidateMapRecordTargetsAgainstTheDatabase(t *testing.T) {
	dsn := os.Getenv("JETS_TEST_DSN")
	if dsn == "" {
		t.Skip("JETS_TEST_DSN is not set")
	}
	ctx := context.Background()
	dbpool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	defer dbpool.Close()
	schema := `CREATE SCHEMA IF NOT EXISTS jetsapi;
		CREATE TABLE IF NOT EXISTS jetsapi.process_mapping (
			key SERIAL PRIMARY KEY, table_name TEXT NOT NULL, data_property TEXT NOT NULL,
			input_column TEXT, function_name TEXT, argument TEXT, default_value TEXT, error_message TEXT,
			user_email TEXT NOT NULL, last_update TIMESTAMP NOT NULL DEFAULT now());
		DELETE FROM jetsapi.process_mapping WHERE table_name IN ('ex_client_Claim', 'ex_other_Claim');
		INSERT INTO jetsapi.process_mapping (table_name, data_property, input_column, user_email) VALUES
			('ex_client_Claim', 'ex:claim_number', 'CLAIM_NO', 'test'),
			('ex_client_Claim', 'tmp:Some_Id', 'SOME_ID', 'test'),
			('ex_client_Claim', 'tmp:Some_Id', 'SOME_ID_2', 'test'),
			('ex_client_Claim', 'tmp:Other_Id', NULL, 'test'),
			('ex_other_Claim', 'tmp:Not_This_Table', 'X', 'test')`
	if _, err := dbpool.Exec(ctx, schema); err != nil {
		t.Fatalf("preparing process_mapping: %v", err)
	}
	defer dbpool.Exec(ctx, `DELETE FROM jetsapi.process_mapping WHERE table_name IN ('ex_client_Claim', 'ex_other_Claim')`)

	cpConfig, pipeConfig := mapRecordTargetsConfig()
	err = validateMapRecordTargets(ctx, dbpool, cpConfig, pipeConfig, mapRecordTargetsEnv(), 0)
	if err == nil || !strings.Contains(err.Error(), ": tmp:Other_Id, tmp:Some_Id.") ||
		strings.Contains(err.Error(), "tmp:Not_This_Table") {
		t.Fatalf("expecting a refusal naming tmp:Other_Id and tmp:Some_Id only, got: %v", err)
	}
	// With no database connection the check is skipped.
	if err := validateMapRecordTargets(ctx, nil, cpConfig, pipeConfig, mapRecordTargetsEnv(), 0); err != nil {
		t.Fatalf("expecting no check without a database, got: %v", err)
	}
}
