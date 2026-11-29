package datatable

// A run whose process names a state machine JetStore does not have is refused
// before its row is written, naming the process and the value. Before, the row
// was inserted as submitted and the start failed after it, so the run stayed
// submitted until it timed out. The database tests use the start fixture of
// session_delete_test.go, so they need JETS_TEST_DSN and are skipped otherwise.

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
)

func TestCheckStateMachineName(t *testing.T) {
	for _, sm := range []string{"cpipesSM", "cpipesNativeSM", "reportsSM"} {
		if err := checkStateMachineName("p", sm); err != nil {
			t.Errorf("%s refused: %v", sm, err)
		}
	}
	cases := []struct{ sm, why string }{
		{"serverSM", "removed in release 3.1.0"},
		{"serverv2SM", "removed in release 3.1.0"},
		{"loaderSM", "removed in release 3.1.0"},
		{"cpipessm", "no such state machine"},
		{"", "no such state machine"},
	}
	for _, c := range cases {
		err := checkStateMachineName("a_process", c.sm)
		if err == nil {
			t.Errorf("%q accepted", c.sm)
			continue
		}
		for _, want := range []string{`"a_process"`, `"` + c.sm + `"`, c.why} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q: error %q does not say %q", c.sm, err, want)
			}
		}
	}
}

// The schema's default is a state machine a start accepts.
func TestStateMachineNameDefaultIsAccepted(t *testing.T) {
	f := newStartFixture(t)
	var sm string
	if err := f.pool.QueryRow(context.Background(),
		`SELECT state_machine_name FROM jetsapi.process_config WHERE process_name = 'proc'`).Scan(&sm); err != nil {
		t.Fatal(err)
	}
	if err := checkStateMachineName("proc", sm); err != nil {
		t.Errorf("a process_config row taking the default: %v", err)
	}
}

func TestStartOnRemovedStateMachineIsRefused(t *testing.T) {
	f := newStartFixture(t)
	if _, err := f.pool.Exec(context.Background(), `UPDATE jetsapi.process_config SET state_machine_name = 'serverv2SM' WHERE process_name = 'proc'`); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		devMode bool
		status  string
	}{
		{"submitted", false, "submitted"},
		{"submitted on a workstation", true, "submitted"},
		{"pending", false, "pending"},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f.ctx.DevMode = c.devMode
			sessionId := "sm" + string(rune('a'+i))
			code, err, panicked := f.submit(sessionId, func(r map[string]any) { r["status"] = c.status })
			if panicked != nil {
				t.Fatalf("the handler panicked: %v", panicked)
			}
			if code != http.StatusBadRequest || err == nil ||
				!strings.Contains(err.Error(), `"proc"`) || !strings.Contains(err.Error(), `"serverv2SM"`) {
				t.Errorf("answered %d, %v; want 400 naming the process and the state machine", code, err)
			}
			if n := f.runs(t, sessionId); n != 0 {
				t.Errorf("%d runs inserted for a refused start, want 0", n)
			}
		})
	}
}

// A pending task whose process row was changed to a removed state machine after
// it was queued fails at its start, naming the process and the value, and
// starts nothing.
func TestPendingTaskOnRemovedStateMachineStartsNothing(t *testing.T) {
	called := false
	saved := startExecution
	startExecution = func(string, map[string]any, string) (string, error) {
		called = true
		return "", nil
	}
	defer func() { startExecution = saved }()
	ctx := &DataTableContext{}
	err := ctx.startStateMachine(&PendingTask{Key: 1, StateMachineName: "serverv2SM", Client: "c",
		ProcessName: "a_process", SessionId: "s1", MainInputFileKey: sql.NullString{String: "k", Valid: true}})
	if err == nil || !strings.Contains(err.Error(), `"a_process"`) || !strings.Contains(err.Error(), `"serverv2SM"`) {
		t.Errorf("got %v, want an error naming the process and the state machine", err)
	}
	if called {
		t.Error("a state machine was started")
	}
}
