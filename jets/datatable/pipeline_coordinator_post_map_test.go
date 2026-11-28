package datatable

// A coordinator map starts its post map pipeline once, and announces its
// failure, with or without a post map event.
//
// The post map pipeline was started by the call that took the map's lock
// (pipeline_coordinator_lock), and the lock row goes with the session that took
// it. So when that session was deleted while other sessions' items kept the map
// row, a later run of the map (a rerun on one of its inputs) found every run
// finished, took the lock again and started the post map pipeline a second
// time. The start now goes with the map's change from in_progress to completed
// (startPostMapWhenDone).
//
// A map with no post map event stores an empty schema_provider_json, and its
// failure notice read that as JSON, failed, and returned an error: no notice was
// sent. It is now sent with the schema provider of what failed the map, unless
// that is a run that ended failed, whose own notice went to the same place.
//
// Uses the fixtures of pipeline_coordinator_count_test.go,
// pipeline_coordinator_purge_test.go and
// pipeline_coordinator_failure_notice_test.go; needs JETS_TEST_DSN.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/artisoft-io/jetstore/jets/compute_pipes"
)

// postMapStarts counts the post map pipelines started while the test runs.
func postMapStarts(t *testing.T) func() int {
	t.Helper()
	var mu sync.Mutex
	n := 0
	base := uploadPostMapEvent
	uploadPostMapEvent = func(key string, buf []byte) error {
		mu.Lock()
		n++
		mu.Unlock()
		return nil
	}
	t.Cleanup(func() { uploadPostMapEvent = base })
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return n
	}
}

// postedFailures captures the failure notifications sent while the test runs
// and returns their bodies so far.
func postedFailures(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var posted []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		posted = append(posted, string(b))
		mu.Unlock()
	}))
	t.Cleanup(server.Close)
	t.Setenv("CPIPES_STATUS_NOTIFICATION_ENDPOINT", server.URL)
	t.Setenv("CPIPES_FAILED_NOTIFICATION_JSON", `{"outcome": "failed", "template": "deployment", "error": "{{error}}"}`)
	t.Setenv("CPIPES_COMPLETED_NOTIFICATION_JSON", `{"outcome": "completed"}`)
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for _, body := range posted {
			if strings.Contains(body, `"outcome": "failed"`) {
				out = append(out, body)
			}
		}
		return out
	}
}

// rerun starts a new run, of session sessionId, on the main input of run peKey,
// as a rerun of that pipeline does, and returns its key.
func rerun(t *testing.T, ctx *DataTableContext, peKey int, sessionId string) int {
	t.Helper()
	var key int
	if err := ctx.Dbpool.QueryRow(context.Background(), `INSERT INTO jetsapi.pipeline_execution_status
		(pipeline_config_key, main_input_registry_key, main_input_file_key, client, process_name,
		 main_object_type, input_session_id, session_id, source_period_key, status, user_email)
		SELECT pipeline_config_key, main_input_registry_key, main_input_file_key, client, process_name,
		 main_object_type, input_session_id, $2, source_period_key, 'submitted', user_email
		FROM jetsapi.pipeline_execution_status WHERE key = $1
		RETURNING key`, peKey, sessionId).Scan(&key); err != nil {
		t.Fatalf("rerunning run %d: %v", peKey, err)
	}
	return key
}

// The ordinary path: one map, every run completes, one post map start, no
// failure notice, and the map is completed.
func TestCoordinatorMapPostMapStartsOnce(t *testing.T) {
	ctx, runs := coordinatorCountFixture(t, map[string]int{"in/once-a.csv": 1, "in/once-b.csv": 1})
	notices := failedNotices(t)
	starts := postMapStarts(t)
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, noticedMap("req-once", "in/once-a.csv", "in/once-b.csv"), ""); err != nil {
		t.Fatal(err)
	}
	r := runs()
	if len(r) != 2 {
		t.Fatalf("%d runs started, want 2", len(r))
	}
	complete(t, ctx, r[0])
	if n := starts(); n != 0 {
		t.Fatalf("the post map pipeline started %d times with a run still running", n)
	}
	complete(t, ctx, r[1])
	// A second call for the map, as a status update retried would make.
	if err := startPostMapWhenDone(ctx.Dbpool, "req-once", "in/once-b.csv#1"); err != nil {
		t.Fatal(err)
	}
	if n := starts(); n != 1 {
		t.Errorf("the post map pipeline started %d times, want 1", n)
	}
	if n := notices(); n != 0 {
		t.Errorf("%d failure notices for a map whose runs all completed, want 0", n)
	}
	if s := mapStatusOf(t, ctx, "req-once"); s != "completed" {
		t.Errorf("the map is %q after its post map pipeline started, want completed", s)
	}
	if locked, _, _ := mapLocked(t, ctx, "req-once"); !locked {
		t.Error("the map's lock was not taken where its post map pipeline started")
	}
}

// Runs of a map that complete at once start one post map pipeline.
func TestCoordinatorMapPostMapStartsOnceForConcurrentCompletions(t *testing.T) {
	keys := map[string]int{}
	files := []string{}
	for _, f := range []string{"a", "b", "c", "d", "e", "f"} {
		keys["in/done-"+f+".csv"] = 1
		files = append(files, "in/done-"+f+".csv")
	}
	ctx, runs := coordinatorCountFixture(t, keys)
	starts := postMapStarts(t)
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, noticedMap("req-done", files...), ""); err != nil {
		t.Fatal(err)
	}
	// Every run's status is written first, so each completion that follows
	// finds every run finished and races for the start.
	for _, k := range runs() {
		if err := updateStatus(ctx.Dbpool, k, "completed", nil); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for _, k := range runs() {
		wg.Add(1)
		go func(k int) {
			defer wg.Done()
			var sessionId string
			if err := ctx.Dbpool.QueryRow(context.Background(),
				`SELECT session_id FROM jetsapi.pipeline_execution_status WHERE key = $1`, k).Scan(&sessionId); err != nil {
				t.Error(err)
				return
			}
			ca := &StatusUpdate{Dbpool: ctx.Dbpool, Status: "completed", PeKey: k}
			if err := ca.updatePipelineCoordinator(sessionId, &SchemaProviderShort{RequestID: "req-done"}); err != nil {
				t.Error(err)
			}
		}(k)
	}
	wg.Wait()
	if n := starts(); n != 1 {
		t.Errorf("%d runs completing at once started the post map pipeline %d times, want 1", len(runs()), n)
	}
}

// The session that started the post map pipeline, and so holds the map's lock,
// is deleted while the other run's item keeps the map row; a rerun of the map
// then completes: the post map pipeline is not started again.
func TestCoordinatorMapPostMapStartsOnceAfterTheLockHolderIsDeleted(t *testing.T) {
	ctx, runs := coordinatorCountFixture(t, map[string]int{"in/again-a.csv": 1, "in/again-b.csv": 1})
	widenedTestPool(t, "session_deletion", "session_registry", "pipeline_execution_status_archive")
	starts := postMapStarts(t)
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, noticedMap("req-again", "in/again-a.csv", "in/again-b.csv"), ""); err != nil {
		t.Fatal(err)
	}
	r := runs()
	complete(t, ctx, r[0])
	complete(t, ctx, r[1])
	if n := starts(); n != 1 {
		t.Fatalf("the post map pipeline started %d times, want 1", n)
	}
	purgeRunSession(t, ctx, "in/again-b.csv#1")
	if locked, items, _ := mapLocked(t, ctx, "req-again"); locked || items != 1 {
		t.Fatalf("after the lock holder's deletion: locked %v, items %d; want false, 1", locked, items)
	}
	complete(t, ctx, rerun(t, ctx, r[0], "in/again-a.csv#rerun"))
	if n := starts(); n != 1 {
		t.Errorf("the post map pipeline started %d times, want 1: the rerun started it again", n)
	}
}

// The same, and the rerun fails: the map's post map pipeline has started, so
// no failure is announced, and the map stays completed.
func TestCoordinatorMapFailureAfterItsPostMapStartIsNotAnnounced(t *testing.T) {
	ctx, runs := coordinatorCountFixture(t, map[string]int{"in/late-a.csv": 1, "in/late-b.csv": 1})
	widenedTestPool(t, "session_deletion", "session_registry", "pipeline_execution_status_archive")
	notices := failedNotices(t)
	starts := postMapStarts(t)
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, noticedMap("req-late", "in/late-a.csv", "in/late-b.csv"), ""); err != nil {
		t.Fatal(err)
	}
	r := runs()
	complete(t, ctx, r[0])
	complete(t, ctx, r[1])
	purgeRunSession(t, ctx, "in/late-b.csv#1")
	fail(t, ctx, rerun(t, ctx, r[0], "in/late-a.csv#rerun"))
	if n := notices(); n != 0 {
		t.Errorf("a run failing after the map's post map pipeline started sent %d failure notices, want 0", n)
	}
	if n := starts(); n != 1 {
		t.Errorf("the post map pipeline started %d times, want 1", n)
	}
	if s := mapStatusOf(t, ctx, "req-late"); s != "completed" {
		t.Errorf("the map is %q, want completed", s)
	}
}

// A run's failure is written as its status before the map hears of it, so a
// sibling completing in between finds every run finished: the post map
// pipeline does not start, and the failure is announced when the map hears it.
func TestCoordinatorMapDoesNotStartWithAFailedRun(t *testing.T) {
	ctx, runs := coordinatorCountFixture(t, map[string]int{"in/split-a.csv": 1, "in/split-b.csv": 1})
	notices := failedNotices(t)
	starts := postMapStarts(t)
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, noticedMap("req-split", "in/split-a.csv", "in/split-b.csv"), ""); err != nil {
		t.Fatal(err)
	}
	r := runs()
	if err := updateStatus(ctx.Dbpool, r[1], "failed", nil); err != nil {
		t.Fatal(err)
	}
	complete(t, ctx, r[0])
	if n := starts(); n != 0 {
		t.Errorf("the post map pipeline started %d times with a failed run", n)
	}
	fail(t, ctx, r[1])
	if n := notices(); n != 1 {
		t.Errorf("%d failure notices, want 1", n)
	}
	if s := mapStatusOf(t, ctx, "req-split"); s != "failed" {
		t.Errorf("the map is %q, want failed", s)
	}
}

// A lock taken by an image before release 4.1.26, which starts the post map
// pipeline without changing the map's status: the map is still in_progress,
// and this image does not start it again.
func TestCoordinatorMapLockedByAnOlderImageIsNotStartedAgain(t *testing.T) {
	ctx, runs := coordinatorCountFixture(t, map[string]int{"in/older-a.csv": 1})
	starts := postMapStarts(t)
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, noticedMap("req-older", "in/older-a.csv"), ""); err != nil {
		t.Fatal(err)
	}
	if err := insertPipelineCoordinatorLock(ctx.Dbpool, "req-older", "older-image"); err != nil {
		t.Fatal(err)
	}
	complete(t, ctx, runs()[0])
	if n := starts(); n != 0 {
		t.Errorf("the post map pipeline started %d times; an older image had started it", n)
	}
	if s := mapStatusOf(t, ctx, "req-older"); s != "in_progress" {
		t.Errorf("the map is %q, want in_progress as the older image left it", s)
	}
}

// A map with no post map event whose runs end failed sends no failure notice of
// its own: each failed run's status update has sent its own, to the same place
// with the same overrides (failRun calls updatePipelineCoordinator directly, so
// those are not posted here). The map is failed and locked all the same.
func TestCoordinatorMapWithNoPostMapEventLeavesAFailedRunToItsOwnNotice(t *testing.T) {
	ctx, runs := coordinatorCountFixture(t, map[string]int{"in/bare-a.csv": 1, "in/bare-b.csv": 1})
	failures := postedFailures(t)
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, countedMap("req-bare", "in/bare-a.csv", "in/bare-b.csv"), ""); err != nil {
		t.Fatal(err)
	}
	r := runs()
	fail(t, ctx, r[0])
	fail(t, ctx, r[1])
	if got := failures(); len(got) != 0 {
		t.Fatalf("the map sent %d failure notices besides its failed runs' own, want 0: %v", len(got), got)
	}
	if s := mapStatusOf(t, ctx, "req-bare"); s != "failed" {
		t.Errorf("the map is %q, want failed", s)
	}
	var locks int
	if err := ctx.Dbpool.QueryRow(context.Background(),
		`SELECT count(*) FROM jetsapi.pipeline_coordinator_lock WHERE request_id = 'req-bare'`).Scan(&locks); err != nil {
		t.Fatal(err)
	}
	if locks != 1 {
		t.Errorf("%d locks on the failed map, want 1", locks)
	}
}

// A map with no post map event whose run ends interrupted announces its failure
// once, with the run's notification templates: an interrupted run sends no
// failure notice of its own.
func TestCoordinatorMapWithNoPostMapEventAnnouncesAnInterruptedRun(t *testing.T) {
	ctx, runs := coordinatorCountFixture(t, map[string]int{"in/bare-i.csv": 1, "in/bare-j.csv": 1})
	failures := postedFailures(t)
	m := countedMap("req-bare-int", "in/bare-i.csv", "in/bare-j.csv")
	for _, s := range m.CoordinatedPipesMap {
		s.NotificationTemplatesOverrides = map[string]string{
			"CPIPES_FAILED_NOTIFICATION_JSON": `{"outcome": "failed", "template": "step", "error": "{{error}}"}`}
	}
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, m, ""); err != nil {
		t.Fatal(err)
	}
	r := runs()
	if err := updateStatus(ctx.Dbpool, r[0], "interrupted", nil); err != nil {
		t.Fatal(err)
	}
	spJson, sessionId, err := GetSchemaProviderJsonFromPipelineKey(ctx.Dbpool, r[0])
	if err != nil {
		t.Fatal(err)
	}
	sp := &SchemaProviderShort{}
	if err := json.Unmarshal([]byte(spJson), sp); err != nil {
		t.Fatal(err)
	}
	ca := &StatusUpdate{Dbpool: ctx.Dbpool, Status: "interrupted", PeKey: r[0], SessionId: sessionId}
	if err := ca.updatePipelineCoordinator(sessionId, sp); err != nil {
		t.Fatal(err)
	}
	fail(t, ctx, r[1])
	got := failures()
	if len(got) != 1 {
		t.Fatalf("the map sent %d failure notices, want 1: %v", len(got), got)
	}
	if !strings.Contains(got[0], `"template": "step"`) || !strings.Contains(got[0], "ended interrupted") {
		t.Errorf("the failure notice is %s; want the step's template and the interrupted run", got[0])
	}
	if s := mapStatusOf(t, ctx, "req-bare-int"); s != "failed" {
		t.Errorf("the map is %q, want failed", s)
	}
}

// A map with no post map event whose second step fails to register announces
// its failure, with the deployment's templates when the step names none.
func TestAFailedMapStepWithNoPostMapEventIsAnnounced(t *testing.T) {
	ctx, _ := coordinatorMapFixture(t)
	failures := postedFailures(t)
	bg := context.Background()
	for _, stmt := range []string{
		`CREATE FUNCTION jetsapi.refuse_bare_step2_insert() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'refused for the test'; END $$`,
		`CREATE TRIGGER refuse_bare_step2_insert BEFORE INSERT ON jetsapi.input_registry
			FOR EACH ROW WHEN (NEW.file_key = 'in/bare-step2.csv') EXECUTE FUNCTION jetsapi.refuse_bare_step2_insert()`,
	} {
		if _, err := ctx.Dbpool.Exec(bg, stmt); err != nil {
			t.Fatalf("%v\n%s", err, stmt)
		}
	}
	m := &compute_pipes.SchemaProviderSpec{Type: "pipeline_coordinator_map", RequestID: "req-bare-step",
		CoordinatedPipesMap: []*compute_pipes.SchemaProviderSpec{
			mapStep("Claims", "in/bare-step1.csv"), mapStep("Claims", "in/bare-step2.csv")}}
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, m, ""); err == nil {
		t.Fatal("the map registered with a step that failed to register")
	}
	got := failures()
	if len(got) != 1 {
		t.Fatalf("the map sent %d failure notices, want 1: %v", len(got), got)
	}
	if !strings.Contains(got[0], `"template": "deployment"`) || !strings.Contains(got[0], "step 2 of 2 failed to register") {
		t.Errorf("the failure notice is %s; want the deployment's template and the step's error", got[0])
	}
	if s := mapStatusOf(t, ctx, "req-bare-step"); s != "failed" {
		t.Errorf("the map is %q, want failed", s)
	}
}
