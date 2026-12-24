package datatable

// StartPendingTasks records a run submitted once its state machine started, only if the run
// is still pending (pendingToSubmittedSQL): a status update that recorded the run while the
// state machine started, a sharding start that failed at once, is kept. Uses the hold
// fixture of pipeline_hold_test.go, so it needs JETS_TEST_DSN and is skipped otherwise.

import (
	"context"
	"net/http"
	"testing"
)

func TestStartPendingTasksKeepsAStatusRecordedWhileItStarted(t *testing.T) {
	f := newHoldFixture(t)
	f.held = true
	for _, s := range []string{"recorded1", "free2"} {
		if code, err, panicked := f.submit(s, func(map[string]any) {}); panicked != nil || err != nil || code != http.StatusOK {
			t.Fatalf("submit %s under the hold: %d, %v, panic %v", s, code, err, panicked)
		}
	}

	// recorded1's state machine fails at once and its status update records it failed
	// (claimIfUnrecorded) before StartExecution returns.
	start := startExecution
	startExecution = func(arn string, input map[string]any, name string) (string, error) {
		if name == "recorded1" {
			if _, err := claimStatus(f.pool, runKey(t, f, name), "failed",
				&FailureInfo{Details: "the sharding start failed"}, claimIfUnrecorded); err != nil {
				t.Fatal(err)
			}
		}
		return start(arn, input, name)
	}
	f.held = false
	if err := f.ctx.StartPendingTasks(); err != nil {
		t.Fatal(err)
	}
	if len(f.started) != 2 {
		t.Fatalf("started %v, want both", f.started)
	}

	var details string
	if err := f.pool.QueryRow(context.Background(), `SELECT failure_details FROM jetsapi.pipeline_execution_status
		WHERE session_id = 'recorded1'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if s := f.status(t, "recorded1"); s != "failed" || details != "the sharding start failed" {
		t.Errorf("recorded1 is %q with %q, want failed with its failure details", s, details)
	}
	// A run nothing recorded is submitted, as it was.
	if s := f.status(t, "free2"); s != "submitted" {
		t.Errorf("free2 is %q, want submitted", s)
	}
}

func runKey(t *testing.T, f *holdFixture, sessionId string) int {
	t.Helper()
	var key int
	if err := f.pool.QueryRow(context.Background(), `SELECT key FROM jetsapi.pipeline_execution_status
		WHERE session_id = $1`, sessionId).Scan(&key); err != nil {
		t.Fatal(err)
	}
	return key
}
