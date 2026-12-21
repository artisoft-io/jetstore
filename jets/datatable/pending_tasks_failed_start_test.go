package datatable

// StartPendingTasks records a run failed when its state machine could not start, only if the
// run is still pending (pendingToFailedSQL): a status update that recorded the run while the
// start failed, an execution that began before StartExecution returned its error, is kept.
// Uses the hold fixture of pipeline_hold_test.go, so it needs JETS_TEST_DSN and is skipped
// otherwise.

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestStartPendingTasksKeepsAStatusRecordedWhileItFailedToStart(t *testing.T) {
	f := newHoldFixture(t)
	f.held = true
	for _, s := range []string{"recorded1", "unrecorded2"} {
		if code, err, panicked := f.submit(s, func(map[string]any) {}); panicked != nil || err != nil || code != http.StatusOK {
			t.Fatalf("submit %s under the hold: %d, %v, panic %v", s, code, err, panicked)
		}
	}

	// Both starts fail. recorded1's execution began and its status update recorded it
	// completed before StartExecution returned its error; nothing recorded unrecorded2.
	startExecution = func(_ string, _ map[string]any, name string) (string, error) {
		f.started = append(f.started, name)
		if name == "recorded1" {
			if _, err := claimStatus(f.pool, runKey(t, f, name), "completed", nil, claimIfUnrecorded); err != nil {
				t.Fatal(err)
			}
		}
		return "", errors.New("the request timed out")
	}
	f.held = false
	if err := f.ctx.StartPendingTasks(); err != nil {
		t.Fatal(err)
	}
	if len(f.started) != 2 {
		t.Fatalf("started %v, want both", f.started)
	}

	details := func(sessionId string) string {
		t.Helper()
		var d *string
		if err := f.pool.QueryRow(context.Background(), `SELECT failure_details FROM jetsapi.pipeline_execution_status
			WHERE session_id = $1`, sessionId).Scan(&d); err != nil {
			t.Fatal(err)
		}
		if d == nil {
			return ""
		}
		return *d
	}
	if s, d := f.status(t, "recorded1"), details("recorded1"); s != "completed" || d != "" {
		t.Errorf("recorded1 is %q with %q, want completed with no failure details", s, d)
	}
	// A run nothing recorded is failed with the start's error, as it was.
	if s, d := f.status(t, "unrecorded2"), details("unrecorded2"); s != "failed" || d != "error while calling StartExecution" {
		t.Errorf("unrecorded2 is %q with %q, want failed with the start's error", s, d)
	}
}
