package compute_pipes

// A run names its pipeline configuration by key. When no pipeline_config row
// has that key (the pipeline was deleted, or its client's configuration was
// loaded again from a script that gave its pipelines new keys), the run's start
// refuses it, naming the run, and the rules step's read of the pipeline's rule
// configuration is an error rather than an empty configuration. Needs
// JETS_TEST_DSN; skipped otherwise.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

func TestARunWhosePipelineIsGone(t *testing.T) {
	pool := purgetest.DB(t, "pipeline_gone")
	ctx := context.Background()
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.process_config
		(process_name, main_rules, is_rule_set, output_tables, user_email)
		VALUES ('proc', 'pipes_config/p.pc.json', 0, '{}', 'system')`)
	var pipelineKey, registryKey, liveRun, goneRun int
	if err := pool.QueryRow(ctx, `INSERT INTO jetsapi.pipeline_config
		(process_name, client, process_config_key, main_process_input_key, main_object_type, main_source_type, rule_config_json, user_email)
		VALUES ('proc', 'c1', 1, 1, 'Claim', 'file', '[{"subject": "s", "predicate": "p", "object": "o", "type": "text"}]', 'system')
		RETURNING key`).Scan(&pipelineKey); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO jetsapi.input_registry
		(client, object_type, file_key, source_period_key, table_name, source_type, session_id, user_email)
		VALUES ('c1', 'Claim', 'k', 1, 'claim_table', 'file', 'f1', 'system') RETURNING key`).Scan(&registryKey); err != nil {
		t.Fatal(err)
	}
	insertRun := func(session string, pipeline int) int {
		var key int
		if err := pool.QueryRow(ctx, `INSERT INTO jetsapi.pipeline_execution_status
			(pipeline_config_key, main_input_registry_key, main_input_file_key, merged_input_registry_keys, client,
			 process_name, main_object_type, session_id, input_session_id, source_period_key, status, user_email)
			VALUES ($1, $2, 'k', '{}', 'c1', 'proc', 'Claim', $3, 'f1', 1, 'submitted', 'u@example.com') RETURNING key`,
			pipeline, registryKey, session).Scan(&key); err != nil {
			t.Fatal(err)
		}
		return key
	}
	liveRun = insertRun("s-live", pipelineKey)
	goneRun = insertRun("s-gone", pipelineKey+100)

	// The start's read: the live run's pipeline is there, the other's is not.
	r, err := queryPipelineConfig(ctx, pool, liveRun)
	if err != nil || !r.pipelineKey.Valid || r.sessionId != "s-live" {
		t.Errorf("the live run: %+v, %v", r, err)
	}
	if err := r.pipelineMissing(liveRun); err != nil {
		t.Errorf("the live run is refused: %v", err)
	}
	r, err = queryPipelineConfig(ctx, pool, goneRun)
	if err != nil || r.pipelineKey.Valid || r.pipelineConfigKey != pipelineKey+100 {
		t.Errorf("the run whose pipeline is gone: %+v, %v", r, err)
	}
	want := fmt.Sprintf("run %d of session s-gone names pipeline configuration %d, which no longer exists", goneRun, pipelineKey+100)
	if err := r.pipelineMissing(goneRun); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the start of a run whose pipeline is gone: %v; want %q", err, want)
	}

	// The rules step's read of the pipeline's rule configuration.
	got, err := readPipelineRuleConfig(pool, &ComputePipesCommonArgs{SessionId: "s-live", PipelineConfigKey: pipelineKey})
	if err != nil || !strings.Contains(got, `"predicate": "p"`) {
		t.Errorf("the live run's rule configuration: %q, %v", got, err)
	}
	_, err = readPipelineRuleConfig(pool, &ComputePipesCommonArgs{SessionId: "s-gone", PipelineConfigKey: pipelineKey + 100})
	if err == nil || !strings.Contains(err.Error(), "session s-gone names pipeline configuration") {
		t.Errorf("the rule configuration of a run whose pipeline is gone: %v; want an error naming the session", err)
	}
}
