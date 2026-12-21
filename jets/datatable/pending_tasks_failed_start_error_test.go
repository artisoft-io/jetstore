package datatable

// StartPendingTasks' error, when a state machine failed to start and the run could not be
// recorded failed either (recordFailedStart), names both: the database's error, which is what
// stopped the loop, and the start's. Until 2026-12-20 it carried the start's error alone,
// under a message saying the update had failed. Uses the hold fixture of
// pipeline_hold_test.go, so it needs JETS_TEST_DSN and is skipped otherwise.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestStartPendingTasksNamesBothErrorsWhenAFailedStartCannotBeRecorded(t *testing.T) {
	f := newHoldFixture(t)
	f.held = true
	if code, err, panicked := f.submit("run1", func(map[string]any) {}); panicked != nil || err != nil || code != http.StatusOK {
		t.Fatalf("submit under the hold: %d, %v, panic %v", code, err, panicked)
	}

	// The start fails, and so does the write recording it: the table refuses a failed run.
	startExecution = func(_ string, _ map[string]any, name string) (string, error) {
		f.started = append(f.started, name)
		return "", errors.New("the request timed out")
	}
	if _, err := f.pool.Exec(context.Background(), `ALTER TABLE jetsapi.pipeline_execution_status
		ADD CONSTRAINT refuse_failed CHECK (status <> 'failed') NOT VALID`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		f.pool.Exec(context.Background(), `ALTER TABLE jetsapi.pipeline_execution_status
			DROP CONSTRAINT IF EXISTS refuse_failed`)
	})

	f.held = false
	err := f.ctx.StartPendingTasks()
	if err == nil {
		t.Fatal("StartPendingTasks returned no error")
	}
	for _, want := range []string{
		"failed to update pipeline status for failed start",
		`violates check constraint "refuse_failed"`, // the database's error
		"error while calling StartExecution",        // the start's (startStateMachine)
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
	if s := f.status(t, "run1"); s != "pending" {
		t.Errorf("run1 is %q, want pending: the write failed", s)
	}
}
