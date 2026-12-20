package datatable

// StartPendingTasks marks a run timed_out when it has stayed submitted longer
// than the cpipes timeout, and moves its last_update to the time-out, as every
// other status change moves it. Needs JETS_TEST_DSN; skipped otherwise.

import (
	"context"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
)

func TestStartPendingTasksTimesOut(t *testing.T) {
	pool := purgetest.DB(t, "pipeline_execution_timeout_test")
	insert := func(sessionId string, age time.Duration) {
		purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_execution_status
			(pipeline_config_key, main_input_registry_key, main_input_file_key, merged_input_registry_keys,
			 client, process_name, main_object_type, session_id, source_period_key, status, user_email, last_update)
			VALUES (1, 1, 'k', '{}', 'c1', 'proc', 'Claim', $1, 1, 'submitted', 'u@example.com', now() - $2::interval)`,
			sessionId, age.String())
	}
	stale := time.Duration(cpipesTimeoutMin+10) * time.Minute
	fresh := time.Duration(cpipesTimeoutMin-10) * time.Minute
	insert("stale", stale)
	insert("fresh", fresh)

	before := time.Now()
	ctx := &DataTableContext{Dbpool: pool}
	if err := ctx.StartPendingTasks(); err != nil {
		t.Fatal(err)
	}

	read := func(sessionId string) (string, time.Time) {
		var status string
		var lastUpdate time.Time
		if err := pool.QueryRow(context.Background(), `SELECT status, last_update
			FROM jetsapi.pipeline_execution_status WHERE session_id = $1`, sessionId).Scan(&status, &lastUpdate); err != nil {
			t.Fatal(err)
		}
		return status, lastUpdate
	}
	status, lastUpdate := read("stale")
	if status != "timed_out" {
		t.Errorf("a run submitted %v ago: status %q, want timed_out", stale, status)
	}
	// The database's clock and this process's may differ a little.
	if lastUpdate.Before(before.Add(-time.Minute)) {
		t.Errorf("a run timed out now has last_update %v, want the time-out (about %v)", lastUpdate, before)
	}
	status, lastUpdate = read("fresh")
	if status != "submitted" {
		t.Errorf("a run submitted %v ago: status %q, want submitted", fresh, status)
	}
	if lastUpdate.After(before.Add(-fresh + time.Minute)) {
		t.Errorf("a run within the timeout has last_update %v, moved from about %v", lastUpdate, before.Add(-fresh))
	}
}
