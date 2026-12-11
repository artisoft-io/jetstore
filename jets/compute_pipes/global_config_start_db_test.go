// The global configuration at a run's start, against a database: the seven
// levels a main input schema provider is assembled from, each set where it
// competes with the level next to it, through shardingInitializeCpipes itself.
//
// Needs JETS_TEST_DSN (see run_manifest_db_test.go); skipped otherwise.
package compute_pipes

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// globalConfigStartTables are the tables the sharding start reads.
var globalConfigStartTables = []string{
	"workspace_registry", "client_registry", "client_org_registry",
	"source_period", "input_registry", "process_config", "pipeline_config",
	"pipeline_execution_status", "source_config", "session_deletion",
}

// startWithLevels writes a pipeline run of client c, organization o, whose
// pipeline configuration, schema event, process and source configuration set
// what the arguments say, and returns its sharding start. registries says
// whether the workspace, client and organization are registered; levels are
// their schema_provider_json, written only when non-nil.
func startWithLevels(t *testing.T, pool *pgxpool.Pool, registries bool, levels *[3]string,
	pipelineProvider, schemaEvent, envJson, sourceConfig string) *CpipesStartup {
	t.Helper()
	ctx := context.Background()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	for _, table := range globalConfigStartTables {
		exec("DELETE FROM jetsapi." + table)
	}
	if registries {
		exec(`INSERT INTO jetsapi.workspace_registry (workspace_name, workspace_uri, user_email) VALUES ('ws_gc', '', 'test')`)
		exec(`INSERT INTO jetsapi.client_registry (client) VALUES ('c')`)
		exec(`INSERT INTO jetsapi.client_org_registry (client, org) VALUES ('c', 'o')`)
		if levels != nil {
			exec(`UPDATE jetsapi.workspace_registry SET schema_provider_json = $1`, levels[0])
			exec(`UPDATE jetsapi.client_registry SET schema_provider_json = $1`, levels[1])
			exec(`UPDATE jetsapi.client_org_registry SET schema_provider_json = $1`, levels[2])
		}
	}
	exec(`INSERT INTO jetsapi.source_period (key, year, month, day, month_period, week_period, day_period)
		VALUES (1, 2026, 12, 10, 600, 2600, 18000)`)
	exec(`INSERT INTO jetsapi.input_registry
		(key, client, org, object_type, file_key, source_period_key, table_name, source_type, schema_provider_json, session_id, user_email)
		VALUES (1, 'c', 'o', 'Claim', 'client=c/org=o/object_type=Claim/year=2026/month=12/day=10/f.csv', 1,
			'c_o_Claim', 'file', $1, 'in_session', 'test')`, schemaEvent)
	exec(`INSERT INTO jetsapi.process_config (key, process_name, main_rules, is_rule_set, output_tables, env_json, state_machine_name, user_email)
		VALUES (1, 'gc_process', 'pipes_config/gc.pc.json', 0, '{}', $1, 'cpipesSM', 'test')`, envJson)
	exec(`INSERT INTO jetsapi.pipeline_config
		(key, process_name, client, process_config_key, main_process_input_key, main_object_type, main_source_type, user_email)
		VALUES (1, 'gc_process', 'c', 1, 1, 'Claim', 'file', 'test')`)
	exec(`INSERT INTO jetsapi.pipeline_execution_status
		(key, pipeline_config_key, main_input_registry_key, client, process_name, main_object_type, input_session_id,
		 session_id, source_period_key, status, user_email)
		VALUES (1, 1, 1, 'c', 'gc_process', 'Claim', 'in_session', 'gc_session', 1, 'submitted', 'test')`)
	exec(`INSERT INTO jetsapi.source_config (key, object_type, client, org, table_name, input_format, schema_provider_json, user_email)
		VALUES (1, 'Claim', 'c', 'o', 'c_o_Claim', 'csv', $1, 'test')`, sourceConfig)

	home := t.TempDir()
	dir := filepath.Join(home, "ws_gc", "pipes_config")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pc := `{"cluster_config": {},
		"schema_providers": [` + pipelineProvider + `],
		"conditional_pipes_config": [{"pipes_config": [
			{"type": "fan_out", "input_channel": {"name": "input_row", "type": "input"}, "apply": []}]}]}`
	if err := os.WriteFile(filepath.Join(dir, "gc.pc.json"), []byte(pc), 0o644); err != nil {
		t.Fatal(err)
	}
	savedHome, savedPrefix, savedSync := workspaceHome, wsPrefix, syncWorkspaceFiles
	workspaceHome, wsPrefix = home, "ws_gc"
	syncWorkspaceFiles = func(*pgxpool.Pool) (bool, error) { return false, nil }
	t.Cleanup(func() { workspaceHome, wsPrefix, syncWorkspaceFiles = savedHome, savedPrefix, savedSync })

	args := &StartComputePipesArgs{PipelineExecKey: 1, SessionId: "gc_session",
		FileKey: "client=c/org=o/object_type=Claim/year=2026/month=12/day=10/f.csv"}
	startup, err := args.shardingInitializeCpipes(ctx, pool)
	if err != nil {
		t.Fatalf("shardingInitializeCpipes: %v", err)
	}
	return startup
}

// Each level overrides the level below it where both set a key, and a key
// only one level sets keeps that level's value. The run's own four levels keep
// the order they had before the global configuration (process_config.env_json
// above the schema event, source_config above both); the global configuration
// is below all four.
func TestGlobalConfigPrecedenceAtTheStart(t *testing.T) {
	pool := manifestTestPool(t, globalConfigStartTables...)
	startup := startWithLevels(t, pool, true, &[3]string{
		// 1 workspace
		`{"read_date_layout": "ws", "delimiter": 59, "env": {"$A": "ws", "$B": "ws"}}`,
		// 2 client
		`{"read_date_layout": "client", "write_date_layout": "client", "env": {"$B": "client", "$C": "client"}}`,
		// 3 client organization
		`{"write_date_layout": "org", "encoding": "org", "output_encoding": "org",
		  "env": {"$C": "org", "$D": "org", "$F": "org", "$H": "org"}}`,
	},
		// 6 the pipeline configuration's main_input schema provider
		`{"type": "default", "key": "_main_input_", "source_type": "main_input", "encoding": "pipeline",
		  "env": {"$D": "pipeline", "$E": "pipeline"}}`,
		// 7 the schema event
		`{"env": {"$E": "event", "$F": "event", "$H": "event"}}`,
		// 4 process_config.env_json
		`{"$F": "process", "$G": "process"}`,
		// 5 source_config.schema_provider_json
		`{"output_encoding": "source", "env": {"$G": "source"}}`,
	)
	sp := startup.MainInputSchemaProviderConfig
	wantEnv := map[string]string{
		"$A": "ws",       // 1, nothing above it
		"$B": "client",   // 2 over 1
		"$C": "org",      // 3 over 2
		"$D": "pipeline", // 6 over 3
		"$E": "event",    // 7 over 6
		"$H": "event",    // 7 over 3
		"$F": "process",  // 4 over 7 and 3: the existing order, kept
		"$G": "source",   // 5 over 4
	}
	for k, want := range wantEnv {
		if got := startup.EnvSettings[k]; got != want {
			t.Errorf("env %s = %v, want %s", k, got, want)
		}
	}
	if sp.ReadDateLayout != "client" || sp.WriteDateLayout != "org" || sp.Encoding != "pipeline" ||
		sp.OutputEncoding != "source" || sp.Delimiter != ';' {
		t.Errorf("read_date_layout %q (want client), write_date_layout %q (want org), encoding %q (want pipeline), "+
			"output_encoding %q (want source), delimiter %q (want ;)",
			sp.ReadDateLayout, sp.WriteDateLayout, sp.Encoding, sp.OutputEncoding, sp.Delimiter)
	}
}

// With no global configuration set, a start is the same whether the run's
// workspace, client and organization are registered with an empty
// schema_provider_json or not registered at all.
func TestGlobalConfigUnsetChangesNothingAtTheStart(t *testing.T) {
	pool := manifestTestPool(t, globalConfigStartTables...)
	run := func(registries bool, levels *[3]string) string {
		startup := startWithLevels(t, pool, registries, levels,
			`{"type": "default", "key": "_main_input_", "source_type": "main_input", "env": {"$P": "p"}}`,
			`{"env": {"$E": "e"}}`, `{"$F": "f"}`, `{"encoding": "s"}`)
		b, err := json.Marshal(startup)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	unregistered := run(false, nil)
	// JETS_GC_DUMP writes it out, to compare with a start of the same run by
	// code that has no global configuration.
	if out := os.Getenv("JETS_GC_DUMP"); out != "" {
		if err := os.WriteFile(out, []byte(unregistered), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := run(true, nil); got != unregistered {
		t.Errorf("registered with NULL:\n%s\nunregistered:\n%s", got, unregistered)
	}
	if got := run(true, &[3]string{"", " ", ""}); got != unregistered {
		t.Errorf("registered with blank text:\n%s\nunregistered:\n%s", got, unregistered)
	}
}
