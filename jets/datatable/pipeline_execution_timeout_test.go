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

// A run of the reports state machine times out after the reports timeout, a fixed hour,
// and a run of a cpipes state machine after the cpipes timeout, whatever the other is: a
// run says which state machine runs it by its process (process_config.state_machine_name).
// A run whose process row is gone takes the cpipes timeout. The cpipes timeout is set
// longer than the reports one here, as JETS_CPIPES_SM_TIMEOUT_MIN=120 sets it, so that a
// reports run past the reports timeout and within the cpipes one tells the two apart.
func TestStartPendingTasksTimesOutEachStateMachineByItsOwnTimeout(t *testing.T) {
	saved := cpipesTimeoutMin
	cpipesTimeoutMin = 130
	t.Cleanup(func() { cpipesTimeoutMin = saved })

	pool := purgetest.DB(t, "pipeline_execution_timeout_sm_test")
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.process_config
		(process_name, state_machine_name, main_rules, is_rule_set, output_tables, user_email)
		VALUES ('reports_proc', 'reportsSM', '', 0, '{}', 'u@example.com'),
		       ('cpipes_proc', 'cpipesSM', '', 0, '{}', 'u@example.com'),
		       ('native_proc', 'cpipesNativeSM', '', 0, '{}', 'u@example.com')`)
	insert := func(sessionId, process string, age time.Duration) {
		purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_execution_status
			(pipeline_config_key, main_input_registry_key, main_input_file_key, merged_input_registry_keys,
			 client, process_name, main_object_type, session_id, source_period_key, status, user_email, last_update)
			VALUES (1, 1, 'k', '{}', 'c1', $1, 'Claim', $2, 1, 'submitted', 'u@example.com', now() - $3::interval)`,
			process, sessionId, age.String())
	}
	minutes := func(m int) time.Duration { return time.Duration(m) * time.Minute }
	cases := []struct {
		sessionId, process string
		age                time.Duration
		want               string
	}{
		{"reports-past", "reports_proc", minutes(reportsTimeoutMin + 5), "timed_out"},
		{"reports-within", "reports_proc", minutes(reportsTimeoutMin - 5), "submitted"},
		{"cpipes-past-reports", "cpipes_proc", minutes(reportsTimeoutMin + 5), "submitted"},
		{"cpipes-past", "cpipes_proc", minutes(cpipesTimeoutMin + 5), "timed_out"},
		{"native-past-reports", "native_proc", minutes(reportsTimeoutMin + 5), "submitted"},
		{"native-past", "native_proc", minutes(cpipesTimeoutMin + 5), "timed_out"},
		{"gone-past-reports", "gone_proc", minutes(reportsTimeoutMin + 5), "submitted"},
		{"gone-past", "gone_proc", minutes(cpipesTimeoutMin + 5), "timed_out"},
	}
	for _, c := range cases {
		insert(c.sessionId, c.process, c.age)
	}
	ctx := &DataTableContext{Dbpool: pool}
	if err := ctx.StartPendingTasks(); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		var status string
		if err := pool.QueryRow(context.Background(), `SELECT status
			FROM jetsapi.pipeline_execution_status WHERE session_id = $1`, c.sessionId).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status != c.want {
			t.Errorf("%s: a run of %s submitted %v ago is %q, want %q", c.sessionId, c.process, c.age, status, c.want)
		}
	}
}
