package datatable

// The pipelines a registered input starts are started each on its own: one
// that does not start leaves the others started. The test skips unless
// JETS_TEST_DSN is set; see the header of scratch_postgres_test.go.

import (
	"context"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/artisoft-io/jetstore/jets/user"
)

// Three automated pipelines take the input, and the second's process names a
// state machine JetStore does not have, so it is refused before its run is
// written. The first and the third get their runs and are started; the error,
// and the log, name the second. Until 2026-12-20 the third got no run.
func TestARegistrationStartsEveryPipelineThatCanStart(t *testing.T) {
	pool := purgetest.DB(t, "pipeline_start_independent")
	ctx := context.Background()
	previousAdmin, previousSecret := user.AdminEmail, user.ApiSecret
	user.AdminEmail, user.ApiSecret = "admin@test", "independent-starts-secret"
	t.Cleanup(func() { user.AdminEmail, user.ApiSecret = previousAdmin, previousSecret })
	savedHeld, savedStart := pipelineHeld, startExecution
	t.Cleanup(func() { pipelineHeld, startExecution = savedHeld, savedStart })
	pipelineHeld = func(context.Context) bool { return false }
	var started []string
	startExecution = func(arn string, input map[string]any, name string) (string, error) {
		started = append(started, name)
		return name, nil
	}

	purgetest.Exec(t, pool, `INSERT INTO jetsapi.users (user_email, name, password, is_active, encrypted_roles)
		VALUES ('admin@test', 'Admin', 'hash', 1, '{}')`)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.session_registry
		(session_id, source_type, client, source_period_key, month_period, week_period, day_period)
		VALUES ('f1', 'file', 'c1', 1, 313, 1357, 9497)`)
	fileKey := "client=c1/object_type=Claim/claims.csv"
	var irKey, piKey int
	if err := pool.QueryRow(ctx, `INSERT INTO jetsapi.input_registry
		(client, org, object_type, file_key, source_period_key, table_name, source_type, session_id, user_email)
		VALUES ('c1', '', 'Claim', $1, 1, 'c1_claim', 'file', 'f1', 'system') RETURNING key`, fileKey).Scan(&irKey); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO jetsapi.process_input
		(client, org, object_type, table_name, source_type, entity_rdf_type, user_email)
		VALUES ('c1', '', 'Claim', 'c1_claim', 'file', 'ex:Claim', 'system') RETURNING key`).Scan(&piKey); err != nil {
		t.Fatal(err)
	}
	pcKeys := map[string]int{}
	for _, p := range []struct{ name, stateMachine string }{
		{"proc_first", "cpipesSM"}, {"proc_second", "noSuchSM"}, {"proc_third", "cpipesSM"}} {
		purgetest.Exec(t, pool, `INSERT INTO jetsapi.process_config
			(process_name, main_rules, is_rule_set, output_tables, state_machine_name, user_email)
			VALUES ('`+p.name+`', 'main.jr', 0, '{}', '`+p.stateMachine+`', 'system')`)
		var key int
		if err := pool.QueryRow(ctx, `INSERT INTO jetsapi.pipeline_config (process_name, client, process_config_key,
			main_process_input_key, main_object_type, main_source_type, automated, user_email)
			VALUES ($1, 'c1', 1, $2, 'Claim', 'file', 1, 'system') RETURNING key`, p.name, piKey).Scan(&key); err != nil {
			t.Fatal(err)
		}
		pcKeys[p.name] = key
	}
	if !(pcKeys["proc_first"] < pcKeys["proc_second"] && pcKeys["proc_second"] < pcKeys["proc_third"]) {
		t.Fatalf("the pipelines are not keyed in order, the premise of this test: %v", pcKeys)
	}
	token, err := user.CreateToken("admin@test")
	if err != nil {
		t.Fatal(err)
	}

	dtc := &DataTableContext{Dbpool: pool}
	out := captureLog(t, func() {
		err = dtc.StartPipelinesForInputRegistryV2(irKey, 1, "f1", "c1", "Claim", fileKey, token)
	})
	if err == nil {
		t.Fatal("a pipeline that did not start returned no error")
	}
	for _, want := range []string{"1 of 3 pipeline(s)", "(proc_second) did not start", `"noSuchSM"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
	for _, other := range []string{"proc_first", "proc_third"} {
		if strings.Contains(err.Error(), other) {
			t.Errorf("the error names %s, which started: %v", other, err)
		}
	}
	wantAll(t, out, "WARNING f1 for input_registry", "(proc_second) did not start")

	runs := map[string]string{}
	rows, err := pool.Query(ctx, `SELECT process_name, status FROM jetsapi.pipeline_execution_status
		WHERE main_input_registry_key = $1`, irKey)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name, status string
		if err := rows.Scan(&name, &status); err != nil {
			t.Fatal(err)
		}
		runs[name] = status
	}
	rows.Close()
	if len(runs) != 2 || runs["proc_first"] != "submitted" || runs["proc_third"] != "submitted" {
		t.Errorf("runs: %v, want proc_first and proc_third submitted and none for proc_second", runs)
	}
	if len(started) != 2 {
		t.Errorf("%d state machines started, want 2", len(started))
	}
}
