package datatable

// The registration of a run's domain tables reads its process's output tables
// through the run's pipeline configuration. A run naming a pipeline that no
// longer exists is refused naming the run and the pipeline, rather than with
// "no rows in result set". Needs JETS_TEST_DSN; skipped otherwise.

import (
	"context"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

func TestRegisterDomainTablesNamesAMissingPipeline(t *testing.T) {
	pool := purgetest.DB(t, "register_missing_pipeline")
	var peKey int
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.process_config
		(process_name, main_rules, is_rule_set, output_tables, user_email)
		VALUES ('proc', 'main.jr', 0, '{a:Claim}', 'system')`)
	if err := pool.QueryRow(context.Background(), `INSERT INTO jetsapi.pipeline_execution_status
		(pipeline_config_key, main_input_file_key, merged_input_registry_keys, client, process_name, main_object_type, session_id,
		 source_period_key, status, user_email)
		VALUES (999, 'k', '{}', 'c1', 'proc', 'Claim', 's-gone', 1, 'submitted', 'u@example.com') RETURNING key`).Scan(&peKey); err != nil {
		t.Fatal(err)
	}
	ca := &StatusUpdate{Dbpool: pool, PeKey: peKey, SessionId: "s-gone"}
	err := ca.RegisterDomainTables()
	if err == nil || !strings.Contains(err.Error(), "of session s-gone names pipeline configuration 999, which no longer exists") {
		t.Errorf("RegisterDomainTables: %v; want the run and its missing pipeline named", err)
	}
}
