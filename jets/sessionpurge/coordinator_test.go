package sessionpurge

// The coordinator rows that are no session's (coordinator.go): a request's map
// row, and a lock taken by a map's registration (register_map) or by a step that
// failed to register (register_step_N). They go with the last of the request's
// registrations, and not before, nor while a run of the map is running; and a
// request no session refers to goes once it is older than the retention.

import (
	"reflect"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/sessionpurge/purgetest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// registerFor writes a live registration of session id whose schema provider
// names the coordinator request requestId, as a map's step registers its file.
func registerFor(t *testing.T, pool *pgxpool.Pool, id, requestId string) {
	t.Helper()
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.input_registry
		(client, object_type, file_key, source_period_key, table_name, source_type, session_id, user_email,
		 schema_provider_json)
		VALUES ('c1', 'ObjectA', 'in/' || $1 || '.csv', 1, 'staging', 'file', $1, 'system', $2)`,
		id, `{"type": "default", "request_id": "`+requestId+`"}`)
}

// deleteNow deletes session id as a user's Delete does, and fails unless it is
// done.
func deleteNow(t *testing.T, pool *pgxpool.Pool, id string) Report {
	t.Helper()
	queue(t, pool, Request{SessionID: id, Client: "c1", Reason: ReasonUser, RequestedBy: "someone@example.com"})
	report, err := Execute(ctx, pool, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Done != 1 || report.Failed != 0 || report.Refused != 0 {
		t.Fatalf("deleting %s: %+v", id, report)
	}
	return report
}

// mapAndLock counts the map row of requestId and its lock row, whoever took it.
func mapAndLock(t *testing.T, pool *pgxpool.Pool, requestId string) (maps, locks int64) {
	t.Helper()
	return count(t, pool, `SELECT count(*) FROM jetsapi.pipeline_coordinator_map WHERE request_id = $1`, requestId),
		count(t, pool, `SELECT count(*) FROM jetsapi.pipeline_coordinator_lock WHERE request_id = $1`, requestId)
}

// A map whose steps started no run took its lock as register_map. Its map and
// lock rows stay while one of its two registrations is live, and go with the
// second; the dry run predicts it.
func TestRegisterMapLockGoesWithTheLastRegistration(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	purgetest.Seed(t, pool, purgetest.Session{ID: "step1", Client: "c1", Registered: true})
	purgetest.Seed(t, pool, purgetest.Session{ID: "step2", Client: "c1", Registered: true})
	registerFor(t, pool, "step1", "req-norun")
	registerFor(t, pool, "step2", "req-norun")
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_coordinator_map (request_id, status, nbr_tasks)
		VALUES ('req-norun', 'in_progress', 0);
		INSERT INTO jetsapi.pipeline_coordinator_lock (request_id, session_id) VALUES ('req-norun', 'register_map')`)

	deleteNow(t, pool, "step1")
	if maps, locks := mapAndLock(t, pool, "req-norun"); maps != 1 || locks != 1 {
		t.Fatalf("with step2's registration live: %d map rows and %d locks, want 1 and 1", maps, locks)
	}

	dry, err := ExecuteRequests(ctx, pool, []Request{{SessionID: "step2", Client: "c1", Reason: ReasonUser,
		RequestedBy: "someone@example.com"}}, Options{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	real := deleteNow(t, pool, "step2")
	if !reflect.DeepEqual(dry, real) {
		t.Errorf("the dry run predicted\n%+v\nthe real run did\n%+v", dry, real)
	}
	if maps, locks := mapAndLock(t, pool, "req-norun"); maps != 0 || locks != 0 {
		t.Errorf("after the last registration: %d map rows and %d locks, want none", maps, locks)
	}
	// step2's own request (the seed's req-step2) and req-norun: two of each.
	if real.Rows["jetsapi.pipeline_coordinator_lock"] != 2 || real.Rows["jetsapi.pipeline_coordinator_map"] != 2 {
		t.Errorf("report %v, want 2 lock rows and 2 map rows", real.Rows)
	}
}

// A map whose second step failed to register took its lock as register_step_2;
// the first step's run completed. Deleting the run's session leaves the map row
// and the lock while the step's registration is live (until release 4.1.26 the
// map row went with its last item); deleting that takes both.
func TestRegisterStepLockGoesWithTheLastRegistration(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	purgetest.Seed(t, pool, purgetest.Session{ID: "reg1", Client: "c1", Registered: true})
	purgetest.Seed(t, pool, purgetest.Session{ID: "run1", Client: "c1", Registered: true})
	registerFor(t, pool, "reg1", "req-step")
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_coordinator_map (request_id, status, nbr_tasks)
		VALUES ('req-step', 'failed', 0);
		INSERT INTO jetsapi.pipeline_coordinator_map_items (request_id, session_id) VALUES ('req-step', 'run1');
		INSERT INTO jetsapi.pipeline_coordinator_lock (request_id, session_id) VALUES ('req-step', 'register_step_2')`)

	deleteNow(t, pool, "run1")
	if maps, locks := mapAndLock(t, pool, "req-step"); maps != 1 || locks != 1 {
		t.Fatalf("with reg1's registration live: %d map rows and %d locks, want 1 and 1", maps, locks)
	}
	deleteNow(t, pool, "reg1")
	if maps, locks := mapAndLock(t, pool, "req-step"); maps != 0 || locks != 0 {
		t.Errorf("after the last registration: %d map rows and %d locks, want none", maps, locks)
	}
}

// A failed map whose runs all failed recorded no item; its lock went with the
// failed run's session. Its map row goes with its last registration.
func TestFailedMapWithNoItemGoesWithTheLastRegistration(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	purgetest.Seed(t, pool, purgetest.Session{ID: "regf", Client: "c1", Registered: true})
	purgetest.Seed(t, pool, purgetest.Session{ID: "runf", Client: "c1", Registered: true, Runs: []string{"failed"}})
	registerFor(t, pool, "regf", "req-failed")
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_coordinator_map (request_id, status, nbr_tasks)
		VALUES ('req-failed', 'failed', 1);
		INSERT INTO jetsapi.pipeline_coordinator_lock (request_id, session_id) VALUES ('req-failed', 'runf')`)

	deleteNow(t, pool, "runf")
	if maps, locks := mapAndLock(t, pool, "req-failed"); maps != 1 || locks != 0 {
		t.Fatalf("with regf's registration live: %d map rows and %d locks, want 1 and 0", maps, locks)
	}
	deleteNow(t, pool, "regf")
	if maps, _ := mapAndLock(t, pool, "req-failed"); maps != 0 {
		t.Errorf("the failed map's row is left after its last registration")
	}
}

// A map still registering its steps is kept, though the deletion leaves it no
// item and no live registration: its registrations are being written.
func TestRegisteringMapIsKept(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	purgetest.Seed(t, pool, purgetest.Session{ID: "regr", Client: "c1", Registered: true})
	registerFor(t, pool, "regr", "req-registering")
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_coordinator_map (request_id, status, nbr_tasks)
		VALUES ('req-registering', 'registering', 0)`)

	deleteNow(t, pool, "regr")
	if maps, _ := mapAndLock(t, pool, "req-registering"); maps != 1 {
		t.Errorf("a map still registering was deleted with its only registration")
	}
}

// registrationKey is the key of session id's registration.
func registrationKey(t *testing.T, pool *pgxpool.Pool, id string) int64 {
	t.Helper()
	return count(t, pool, `SELECT key FROM jetsapi.input_registry WHERE session_id = $1`, id)
}

// runReading seeds session id with one run of the given status reading the
// registration of session input, as a run a map's step started.
func runReading(t *testing.T, pool *pgxpool.Pool, id, status, input string) {
	t.Helper()
	purgetest.Seed(t, pool, purgetest.Session{ID: id, Client: "c1", Registered: true, Runs: []string{status}})
	purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_execution_status
		SET input_session_id = $2, main_input_registry_key = $3 WHERE session_id = $1`,
		id, input, registrationKey(t, pool, input))
}

// A map of two steps: the first step's run completed, the second's is still
// submitted. Deleting the session of the run that completed, the map's only
// item, keeps the map row: the running run needs it to start the post map
// pipeline (JM-408; until release 4.1.26 the map row went with its last item).
// The map row stays too when the running run's registration is marked deleted,
// which a deletion refuses while the run is submitted: the run alone keeps it.
func TestMapRowKeptWhileARunOfTheMapRuns(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	purgetest.Seed(t, pool, purgetest.Session{ID: "reg1", Client: "c1", Registered: true})
	purgetest.Seed(t, pool, purgetest.Session{ID: "reg2", Client: "c1", Registered: true})
	registerFor(t, pool, "reg1", "req-running")
	registerFor(t, pool, "reg2", "req-running")
	runReading(t, pool, "run1", "completed", "reg1")
	runReading(t, pool, "run2", "submitted", "reg2")
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_coordinator_map (request_id, status, nbr_tasks)
		VALUES ('req-running', 'in_progress', 2);
		INSERT INTO jetsapi.pipeline_coordinator_map_items (request_id, session_id) VALUES ('req-running', 'run1')`)

	purgetest.Exec(t, pool, `UPDATE jetsapi.input_registry SET deleted_at = now() WHERE session_id = 'reg2'`)
	deleteNow(t, pool, "run1")
	if maps, _ := mapAndLock(t, pool, "req-running"); maps != 1 {
		t.Fatalf("the map row was deleted with its last item while a run of the map is submitted")
	}
	deleteNow(t, pool, "reg1")
	if maps, _ := mapAndLock(t, pool, "req-running"); maps != 1 {
		t.Fatalf("the map row was deleted with the last live registration while a run of the map is submitted")
	}
	// The run completes, records its item and takes the lock where the post map
	// pipeline starts; its session's deletion takes the map row, nothing of the
	// request being left.
	purgetest.Exec(t, pool, `UPDATE jetsapi.pipeline_execution_status SET status = 'completed' WHERE session_id = 'run2';
		INSERT INTO jetsapi.pipeline_coordinator_map_items (request_id, session_id) VALUES ('req-running', 'run2');
		INSERT INTO jetsapi.pipeline_coordinator_lock (request_id, session_id) VALUES ('req-running', 'run2')`)
	deleteNow(t, pool, "run2")
	if maps, locks := mapAndLock(t, pool, "req-running"); maps != 0 || locks != 0 {
		t.Errorf("after the last run: %d map rows and %d locks, want none", maps, locks)
	}
}

// A run that completes while a later step is still registering records its
// item on a registering map. Deleting its session keeps the map row, which the
// registration is about to open to its runs.
func TestRegisteringMapKeptWithItsLastItem(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	purgetest.Seed(t, pool, purgetest.Session{ID: "runr", Client: "c1", Registered: true})
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_coordinator_map (request_id, status, nbr_tasks)
		VALUES ('req-early', 'registering', 0);
		INSERT INTO jetsapi.pipeline_coordinator_map_items (request_id, session_id) VALUES ('req-early', 'runr')`)
	deleteNow(t, pool, "runr")
	if maps, _ := mapAndLock(t, pool, "req-early"); maps != 1 {
		t.Errorf("a registering map was deleted with its last item")
	}
}

// insertMap writes the map row of requestId with status, registered ageDays ago.
func insertMap(t *testing.T, pool *pgxpool.Pool, requestId, status string, ageDays int) {
	t.Helper()
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_coordinator_map (request_id, status, created_at)
		VALUES ($1, $2, now() - make_interval(days => $3))`, requestId, status, ageDays)
}

// The requests no session refers to (JM-407), and the ones it keeps. A map
// whose first step failed to register, having registered nothing, keeps its map
// row and its register_step_1 lock, and no deletion reaches them; nor a map whose
// registration stopped before its first step, which stays registering. They go
// once older than the retention, whatever their status; a lock whose map row is
// gone goes at any age. A map younger than the retention, one with an item, one
// a live registration names and one with a run still submitted are kept.
func TestUnreferencedRequestsGoAfterTheRetention(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	insertMap(t, pool, "req-step1", "failed", 40)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_coordinator_lock (request_id, session_id)
		VALUES ('req-step1', 'register_step_1')`)
	insertMap(t, pool, "req-stopped", "registering", 40)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_coordinator_lock (request_id, session_id)
		VALUES ('req-nomap', 'register_step_2')`)

	insertMap(t, pool, "req-young", "failed", 5)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_coordinator_lock (request_id, session_id)
		VALUES ('req-young', 'register_step_1')`)
	insertMap(t, pool, "req-item", "in_progress", 40)
	purgetest.Exec(t, pool, `INSERT INTO jetsapi.pipeline_coordinator_map_items (request_id, session_id)
		VALUES ('req-item', 'run-item')`)
	purgetest.Seed(t, pool, purgetest.Session{ID: "reg-live", Client: "c1", Registered: true})
	registerFor(t, pool, "reg-live", "req-live")
	insertMap(t, pool, "req-live", "in_progress", 40)
	purgetest.Seed(t, pool, purgetest.Session{ID: "reg-marked", Client: "c1", Registered: true})
	registerFor(t, pool, "reg-marked", "req-run")
	runReading(t, pool, "run-sub", "submitted", "reg-marked")
	purgetest.Exec(t, pool, `UPDATE jetsapi.input_registry SET deleted_at = now() WHERE session_id = 'reg-marked'`)
	insertMap(t, pool, "req-run", "in_progress", 40)

	before := time.Now().AddDate(0, 0, -30)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dryLocks, dryMaps, err := PurgeUnreferencedRequests(ctx, tx, before)
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	locks, maps, err := PurgeUnreferencedRequests(ctx, pool, before)
	if err != nil {
		t.Fatal(err)
	}
	if locks != 2 || maps != 2 {
		t.Errorf("deleted %d lock rows and %d map rows, want 2 and 2", locks, maps)
	}
	if dryLocks != locks || dryMaps != maps {
		t.Errorf("rolled back it deleted %d and %d, committed %d and %d", dryLocks, dryMaps, locks, maps)
	}
	for _, gone := range []string{"req-step1", "req-stopped", "req-nomap"} {
		if m, l := mapAndLock(t, pool, gone); m != 0 || l != 0 {
			t.Errorf("%s: %d map rows and %d locks left, want none", gone, m, l)
		}
	}
	for _, kept := range []string{"req-young", "req-item", "req-live", "req-run"} {
		if m, _ := mapAndLock(t, pool, kept); m != 1 {
			t.Errorf("%s: the map row was deleted", kept)
		}
	}
	if _, l := mapAndLock(t, pool, "req-young"); l != 1 {
		t.Errorf("req-young: the lock of a map younger than the retention was deleted")
	}
}

// On a database not yet migrated, pipeline_coordinator_map has no created_at: no
// map has an age, so none is deleted, and the statement does not fail. A lock
// whose map row is gone still goes.
func TestUnreferencedRequestsWithoutCreatedAt(t *testing.T) {
	pool := purgetest.DB(t, testDB)
	purgetest.Exec(t, pool, `ALTER TABLE jetsapi.pipeline_coordinator_map DROP COLUMN created_at;
		INSERT INTO jetsapi.pipeline_coordinator_map (request_id, status) VALUES ('req-old', 'failed');
		INSERT INTO jetsapi.pipeline_coordinator_lock (request_id, session_id) VALUES ('req-old', 'register_step_1'),
			('req-nomap', 'register_map')`)
	locks, maps, err := PurgeUnreferencedRequests(ctx, pool, time.Now().AddDate(1, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if locks != 1 || maps != 0 {
		t.Errorf("deleted %d lock rows and %d map rows, want 1 and 0", locks, maps)
	}
	if m, l := mapAndLock(t, pool, "req-old"); m != 1 || l != 1 {
		t.Errorf("req-old: %d map rows and %d locks, want 1 and 1", m, l)
	}
}
