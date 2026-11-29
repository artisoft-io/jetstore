package datatable

// A run a workstation is to start whose process holds a devmode code the
// workstation does not run is refused before its row is written, naming the
// process and the value. Before, a code of the server path removed in release
// 3.1.0 (run_server_only, run_server_reports, the column's default) inserted
// the row and failed the run with "unknown devModeCode", and any other value
// marked the run completed having run nothing. A deployment does not read the
// code. The database tests use the start fixture of session_delete_test.go, so
// they need JETS_TEST_DSN and are skipped otherwise.

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestCheckDevModeCode(t *testing.T) {
	for _, code := range []string{"run_cpipes_only", "run_cpipes_reports", "run_reports_only"} {
		if err := checkDevModeCode("p", code); err != nil {
			t.Errorf("%s refused: %v", code, err)
		}
	}
	cases := []struct{ code, why string }{
		{"run_server_only", "removed in release 3.1.0"},
		{"run_server_reports", "removed in release 3.1.0"},
		{"run_cpipes", "no such code"},
		{"", "no such code"},
	}
	for _, c := range cases {
		err := checkDevModeCode("a_process", c.code)
		if err == nil {
			t.Errorf("%q accepted", c.code)
			continue
		}
		for _, want := range []string{`"a_process"`, `"` + c.code + `"`, c.why} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q: error %q does not say %q", c.code, err, want)
			}
		}
	}
}

// The schema's default is a devmode code a workstation runs.
func TestDevModeCodeDefaultIsAccepted(t *testing.T) {
	f := newStartFixture(t)
	var code string
	if err := f.pool.QueryRow(context.Background(),
		`SELECT devmode_code FROM jetsapi.process_config WHERE process_name = 'proc'`).Scan(&code); err != nil {
		t.Fatal(err)
	}
	if err := checkDevModeCode("proc", code); err != nil {
		t.Errorf("a process_config row taking the default: %v", err)
	}
}

func TestWorkstationStartOnAnUnknownDevModeCodeIsRefused(t *testing.T) {
	f := newStartFixture(t)
	f.ctx.DevMode = true
	for i, code := range []string{"run_server_only", "run_server_reports", "no_such_code"} {
		t.Run(code, func(t *testing.T) {
			if _, err := f.pool.Exec(context.Background(), `UPDATE jetsapi.process_config
				SET devmode_code = $1, state_machine_name = 'cpipesSM' WHERE process_name = 'proc'`, code); err != nil {
				t.Fatal(err)
			}
			sessionId := "dm" + string(rune('a'+i))
			status, err, panicked := f.submit(sessionId, func(map[string]any) {})
			if panicked != nil {
				t.Fatalf("the handler panicked: %v", panicked)
			}
			if status != http.StatusBadRequest || err == nil ||
				!strings.Contains(err.Error(), `"proc"`) || !strings.Contains(err.Error(), `"`+code+`"`) {
				t.Errorf("answered %d, %v; want 400 naming the process and the devmode code", status, err)
			}
			if n := f.runs(t, sessionId); n != 0 {
				t.Errorf("%d runs inserted for a refused start, want 0", n)
			}
		})
	}
}

// A deployment does not read the devmode code: a process still holding one of
// the server path starts its state machine as before.
func TestDeploymentStartIgnoresTheDevModeCode(t *testing.T) {
	f := newStartFixture(t)
	if _, err := f.pool.Exec(context.Background(), `UPDATE jetsapi.process_config
		SET devmode_code = 'run_server_reports', state_machine_name = 'cpipesSM' WHERE process_name = 'proc'`); err != nil {
		t.Fatal(err)
	}
	var started []string
	saved := startExecution
	startExecution = func(arn string, input map[string]any, name string) (string, error) {
		started = append(started, name)
		return name, nil
	}
	t.Cleanup(func() { startExecution = saved })
	action := &DataTableAction{
		Action:      "insert_rows",
		FromClauses: []FromClause{{Schema: "jetsapi", Table: "pipeline_execution_status"}},
		Data: []map[string]any{{
			"pipeline_config_key": 1, "main_input_registry_key": f.registryKey, "main_input_file_key": "k",
			"merged_input_registry_keys": "{}", "file_key": "k",
			"client": "c1", "process_name": "proc", "main_object_type": "Claim",
			"session_id": "dmdeploy", "source_period_key": 1, "status": "submitted", "user_email": "u@example.com",
		}},
		SkipThrottling: true,
	}
	results := map[string]any{}
	if _, code, err := f.ctx.InsertPipelineExecutionStatus(action, 0, &results, ""); code != http.StatusOK || err != nil {
		t.Fatalf("answered %d, %v", code, err)
	}
	if len(started) != 1 {
		t.Errorf("%d state machines started, want 1", len(started))
	}
}

// Another caller of the local run is refused too, and runs nothing: before, a
// code that was none of the known ones fell through every branch and the run
// was marked completed.
func TestRunPipelineLocallyRefusesAnUnknownCode(t *testing.T) {
	ctx := &DataTableContext{DevMode: true}
	results := map[string]any{}
	for _, code := range []string{"run_server_only", "", "no_such_code"} {
		err := ctx.runPipelineLocally(code, &PendingTask{Key: 1, Client: "c", ProcessName: "a_process",
			SessionId: "s1"}, &results)
		if err == nil || !strings.Contains(err.Error(), `"a_process"`) {
			t.Errorf("%q: got %v, want an error naming the process", code, err)
		}
	}
}
