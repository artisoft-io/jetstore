package datatable

// The pipeline hold (jets/pipelinehold): while it is on, a start is recorded as
// pending and starts no state machine, and StartPendingTasks leaves it pending;
// released, StartPendingTasks starts it. The hold is stubbed (pipelineHeld) and
// so is the start (startExecution). The database tests use the start fixture
// of session_delete_test.go, so they need JETS_TEST_DSN and are skipped
// otherwise:
//
//	docker run -d --rm --name hold-pg -e POSTGRES_PASSWORD=pw -p 5483:5432 postgres:16
//	JETS_TEST_DSN=postgres://postgres:pw@localhost:5483/postgres \
//	  go test -count=1 -run 'Hold' ./jets/datatable/

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/utils"
)

// holdFixture is the start fixture with the file staged, which
// StartPendingTasks reads, and the hold and the start stubbed.
type holdFixture struct {
	*startFixture
	held    bool
	started []string
}

func newHoldFixture(t *testing.T) *holdFixture {
	t.Helper()
	f := &holdFixture{startFixture: newStartFixture(t)}
	if _, err := f.pool.Exec(context.Background(), `INSERT INTO jetsapi.file_key_staging
		(client, object_type, file_key, file_size, source_period_key) VALUES ('c1', 'Claim', 'k', 10, 1)`); err != nil {
		t.Fatal(err)
	}
	savedHeld, savedStart := pipelineHeld, startExecution
	pipelineHeld = func(context.Context) bool { return f.held }
	startExecution = func(_ string, _ map[string]any, name string) (string, error) {
		f.started = append(f.started, name)
		return name, nil
	}
	t.Cleanup(func() { pipelineHeld, startExecution = savedHeld, savedStart })
	return f
}

func (f *holdFixture) status(t *testing.T, sessionId string) string {
	t.Helper()
	var s string
	if err := f.pool.QueryRow(context.Background(),
		`SELECT status FROM jetsapi.pipeline_execution_status WHERE session_id = $1`, sessionId).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestHoldPendsAStartAndReleaseStartsIt(t *testing.T) {
	f := newHoldFixture(t)
	f.held = true

	code, err, panicked := f.submit("held1", func(map[string]any) {})
	if panicked != nil || err != nil || code != http.StatusOK {
		t.Fatalf("submit under the hold: %d, %v, panic %v", code, err, panicked)
	}
	if s := f.status(t, "held1"); s != "pending" {
		t.Errorf("status under the hold %q, want pending", s)
	}
	if len(f.started) != 0 {
		t.Errorf("started under the hold: %v", f.started)
	}

	// Still held: StartPendingTasks leaves it.
	if err := f.ctx.StartPendingTasks(); err != nil {
		t.Fatal(err)
	}
	if s := f.status(t, "held1"); s != "pending" || len(f.started) != 0 {
		t.Errorf("after StartPendingTasks under the hold: status %q, started %v", s, f.started)
	}

	// Released: it starts.
	f.held = false
	if err := f.ctx.StartPendingTasks(); err != nil {
		t.Fatal(err)
	}
	if s := f.status(t, "held1"); s != "submitted" {
		t.Errorf("status after the release %q, want submitted", s)
	}
	if len(f.started) != 1 || f.started[0] != "held1" {
		t.Errorf("started after the release: %v, want [held1]", f.started)
	}
}

// SkipThrottling does not get past the hold.
func TestHoldBeatsSkipThrottling(t *testing.T) {
	f := newHoldFixture(t)
	f.held = true
	action := &DataTableAction{
		Action:         "insert_rows",
		FromClauses:    []FromClause{{Schema: "jetsapi", Table: "pipeline_execution_status"}},
		SkipThrottling: true,
		Data: []map[string]any{{
			"pipeline_config_key": 1, "main_input_registry_key": f.registryKey, "main_input_file_key": "k",
			"merged_input_registry_keys": "{}", "file_key": "k",
			"client": "c1", "process_name": "proc", "main_object_type": "Claim",
			"session_id": "held2", "source_period_key": 1, "status": "submitted", "user_email": "u@example.com",
		}},
	}
	results := map[string]any{}
	if _, code, err := f.ctx.InsertPipelineExecutionStatus(action, 0, &results, ""); err != nil || code != http.StatusOK {
		t.Fatalf("submit: %d, %v", code, err)
	}
	if s := f.status(t, "held2"); s != "pending" || len(f.started) != 0 {
		t.Errorf("status %q, started %v; want pending and none", s, f.started)
	}
}

// With no hold the start is what it was: submitted, and started.
func TestNoHoldStartsAtOnce(t *testing.T) {
	f := newHoldFixture(t)
	code, err, panicked := f.submit("free1", func(map[string]any) {})
	if panicked != nil || err != nil || code != http.StatusOK {
		t.Fatalf("submit: %d, %v, panic %v", code, err, panicked)
	}
	if s := f.status(t, "free1"); s != "submitted" || len(f.started) != 1 {
		t.Errorf("status %q, started %v; want submitted and one start", s, f.started)
	}
}

// A workstation is not held: in dev mode a start runs the pipeline on the
// machine rather than through a state machine, and the hold is not consulted.
//
// The binaries it runs are stubs in a JETS_BIN_DIR of the test's own. Without them
// the start executes the local_test_driver and run_reports installed on the
// machine, with the shell's environment: with a database and a bucket configured
// there, that is a run against them.
func TestHoldNotConsultedInDevMode(t *testing.T) {
	f := newHoldFixture(t)
	binDir := t.TempDir()
	argsFile := filepath.Join(binDir, "args")
	stub := fmt.Sprintf("#!/bin/sh\necho \"$(basename \"$0\") $*\" >> '%s'\n", argsFile)
	for _, name := range []string{"local_test_driver", "run_reports"} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(utils.JetsBinDirEnvVar, binDir)
	f.held = true
	f.ctx.DevMode = true
	asked := false
	pipelineHeld = func(context.Context) bool { asked = true; return true }
	code, err, panicked := f.submit("dev1", func(map[string]any) {})
	if panicked != nil || err != nil || code != http.StatusOK {
		t.Errorf("submit in dev mode: %d, %v, panic %v", code, err, panicked)
	}
	if asked {
		t.Error("the hold was read in dev mode")
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("the start did not run the binaries of JETS_BIN_DIR: %v", err)
	}
	for _, want := range []string{"local_test_driver -pipeline_execution_key 1 -file_key k -session_id dev1\n",
		"-sessionId dev1 "} {
		if !strings.Contains(string(args), want) {
			t.Errorf("the start ran %q, without %q", args, want)
		}
	}
	if s := f.status(t, "dev1"); s != "completed" || len(f.started) != 0 {
		t.Errorf("status %q, state machines started %v; want completed and none", s, f.started)
	}
}
