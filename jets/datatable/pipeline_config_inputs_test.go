package datatable

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// The pipeline configuration save refuses a pipeline reading another client's
// process input, with a 400 naming the pipeline and the input, and writes
// nothing; so does the process input edit that would move an input a pipeline
// reads to another client. Before December 2026 both were written.
func TestInsertRowsRefusesAPipelineReadingAnotherClientsInput(t *testing.T) {
	f := newUAFixture(t)
	ctx := context.Background()
	defs := jetsSchemaTables(t)
	for _, name := range []string{"pipeline_config", "process_input"} {
		if _, err := f.pool.Exec(ctx, "DROP TABLE IF EXISTS jetsapi."+name); err != nil {
			t.Fatal(err)
		}
		if err := defs[name].UpdateTableSchema(f.pool, true); err != nil {
			t.Fatalf("creating jetsapi.%s: %v", name, err)
		}
	}
	if _, err := f.pool.Exec(ctx, `INSERT INTO jetsapi.process_input (key, client, org, object_type, table_name, source_type,
		lookback_periods, entity_rdf_type, user_email) VALUES
		(11, 'client_a', '', 'Claim', 'client_a_Claim', 'file', 0, 'a:Claim', 'u'),
		(12, 'client_a', '', 'Member', 'client_a_Member', 'file', 0, 'a:Member', 'u'),
		(21, 'client_b', '', 'Claim', 'client_b_Claim', 'file', 0, 'a:Claim', 'u')`); err != nil {
		t.Fatal(err)
	}
	write := func(table string, row map[string]any) (int, error) {
		_, status, err := f.ctx.InsertRows(&DataTableAction{
			Action: "insert_rows", FromClauses: []FromClause{{Table: table}}, Data: []map[string]any{row},
		}, f.tokens[uaEngineer])
		return status, err
	}
	// As the pipeline configuration flow sends it: keys as JSON numbers.
	pipeline := func(main float64, merged, injected []any) map[string]any {
		return map[string]any{"process_name": "Map_A", "client": "client_a", "process_config_key": float64(1),
			"main_process_input_key": main, "merged_process_input_keys": merged, "injected_process_input_keys": injected,
			"main_object_type": "Claim", "main_source_type": "file", "automated": float64(0), "description": "",
			"rule_config_json": "[]", "source_period_type": "month_period", "user_email": "u"}
	}
	count := func() int {
		var n int
		if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.pipeline_config`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	refused := func(what string, status int, err error, input string) {
		t.Helper()
		if status != http.StatusBadRequest || err == nil ||
			!strings.Contains(err.Error(), "may not read a process input of another client") ||
			!strings.Contains(err.Error(), input) {
			t.Errorf("%s: %d %v", what, status, err)
		}
	}

	status, err := write("pipeline_config", pipeline(21, []any{}, []any{}))
	refused("an insert on another client's main input", status, err,
		"a new pipeline_config (process Map_A, client client_a) reads, as its main input, process_input 21 of client client_b")
	status, err = write("pipeline_config", pipeline(11, []any{float64(12)}, []any{float64(21)}))
	refused("an insert on another client's injected input", status, err, "as its injected input, process_input 21 of client client_b")
	if n := count(); n != 0 {
		t.Fatalf("%d pipelines written by refused inserts", n)
	}
	if status, err := write("pipeline_config", pipeline(11, []any{float64(12)}, []any{})); status != http.StatusOK || err != nil {
		t.Fatalf("an insert on the client's own inputs: %d %v", status, err)
	}
	var key float64
	if err := f.pool.QueryRow(ctx, `SELECT key FROM jetsapi.pipeline_config`).Scan(&key); err != nil {
		t.Fatal(err)
	}

	update := pipeline(11, []any{float64(12), float64(21)}, []any{})
	update["key"] = key
	status, err = write("update/pipeline_config", update)
	refused("an update on another client's merged input", status, err, "as its merged input, process_input 21 of client client_b")
	var merged string
	if err := f.pool.QueryRow(ctx, `SELECT merged_process_input_keys::text FROM jetsapi.pipeline_config`).Scan(&merged); err != nil || merged != "{12}" {
		t.Errorf("the refused update was written: %q (%v)", merged, err)
	}

	input := map[string]any{"key": float64(12), "client": "client_b", "org": "", "object_type": "Member",
		"table_name": "client_b_Member", "source_type": "file", "lookback_periods": float64(0),
		"entity_rdf_type": "a:Member", "user_email": "u"}
	status, err = write("update2/process_input", input)
	refused("an edit moving a merged input to another client", status, err, "as its merged input, process_input 12 of client client_b")
	input["client"], input["table_name"] = "client_a", "client_a_Member2"
	if status, err := write("update2/process_input", input); status != http.StatusOK || err != nil {
		t.Errorf("an edit keeping the client: %d %v", status, err)
	}
}
