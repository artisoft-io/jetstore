package datatable

// A coordinator map announces its failure once, however many of its runs fail.
//
// The notice was sent by whichever failing run took the map's lock
// (pipeline_coordinator_lock, keyed on the request id), and the lock row goes
// with the session that took it. So when that session was deleted while another
// run of the map was still running, the map row stayed (the running run's input
// names the map), the lock row did not, and the second run's failure took the
// lock again and sent a second failure notice. The notice now goes with the
// map's change to failed, which one call makes (failPipelineCoordinatorMap).
//
// Uses the fixtures of pipeline_coordinator_count_test.go and
// pipeline_coordinator_purge_test.go; needs JETS_TEST_DSN.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/artisoft-io/jetstore/jets/compute_pipes"
)

// failedNotices captures the failure notifications sent while the test runs and
// returns their count so far.
func failedNotices(t *testing.T) func() int {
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
	t.Setenv("CPIPES_FAILED_NOTIFICATION_JSON", `{"outcome": "failed", "error": "{{error}}"}`)
	t.Setenv("CPIPES_COMPLETED_NOTIFICATION_JSON", `{"outcome": "completed"}`)
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, body := range posted {
			if strings.Contains(body, `"outcome": "failed"`) {
				n++
			}
		}
		return n
	}
}

// fail finishes run peKey failed, as CoordinateWork does for the coordinator.
func fail(t *testing.T, ctx *DataTableContext, peKey int) {
	t.Helper()
	if err := failRun(ctx, peKey); err != nil {
		t.Fatal(err)
	}
}

// failRun is fail, returning its error, for a goroutine.
func failRun(ctx *DataTableContext, peKey int) error {
	if err := updateStatus(ctx.Dbpool, peKey, "failed", nil); err != nil {
		return err
	}
	spJson, sessionId, err := GetSchemaProviderJsonFromPipelineKey(ctx.Dbpool, peKey)
	if err != nil {
		return err
	}
	sp := &SchemaProviderShort{}
	if err := json.Unmarshal([]byte(spJson), sp); err != nil {
		return fmt.Errorf("schema provider of run %d: %v (%s)", peKey, err, spJson)
	}
	ca := &StatusUpdate{Dbpool: ctx.Dbpool, Status: "failed", PeKey: peKey, SessionId: sessionId,
		FailureDetails: "run " + sessionId + " failed"}
	if err := ca.updatePipelineCoordinator(sessionId, sp); err != nil {
		return fmt.Errorf("updatePipelineCoordinator for run %d: %v", peKey, err)
	}
	return nil
}

// noticedMap is countedMap with a post map event, whose schema provider the
// failure notice is sent with. No run of these maps completes, so the post map
// pipeline never starts and nothing is uploaded.
func noticedMap(requestId string, fileKeys ...string) *compute_pipes.SchemaProviderSpec {
	m := countedMap(requestId, fileKeys...)
	m.PostMapEvent = &compute_pipes.SchemaProviderSpec{Type: "default", Client: testClient, FileKey: "in/post.csv"}
	return m
}

func mapStatusOf(t *testing.T, ctx *DataTableContext, requestId string) string {
	t.Helper()
	var status string
	if err := ctx.Dbpool.QueryRow(context.Background(),
		`SELECT status FROM jetsapi.pipeline_coordinator_map WHERE request_id = $1`, requestId).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

// Two runs of a map fail, the first one's session deleted in between: one
// notice.
func TestCoordinatorMapFailureNoticeOnceAfterTheLockHolderIsDeleted(t *testing.T) {
	ctx, runs := coordinatorCountFixture(t, map[string]int{"in/notice-a.csv": 1, "in/notice-b.csv": 1})
	widenedTestPool(t, "session_deletion", "session_registry", "pipeline_execution_status_archive")
	notices := failedNotices(t)
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, noticedMap("req-notice", "in/notice-a.csv", "in/notice-b.csv"), ""); err != nil {
		t.Fatal(err)
	}
	r := runs()
	if len(r) != 2 {
		t.Fatalf("%d runs started, want 2", len(r))
	}
	fail(t, ctx, r[0])
	if n := notices(); n != 1 {
		t.Fatalf("the map's first failed run sent %d failure notices, want 1", n)
	}
	// The failed run's session, which took the map's lock: the second run is
	// still submitted, so the map row stays.
	purgeRunSession(t, ctx, "in/notice-a.csv#1")
	if s := mapStatusOf(t, ctx, "req-notice"); s != "failed" {
		t.Fatalf("after the first run's session was deleted the map is %q, want failed", s)
	}
	fail(t, ctx, r[1])
	if n := notices(); n != 1 {
		t.Errorf("the map sent %d failure notices, want 1: the second run's failure announced it again", n)
	}
}

// Two runs of a map fail with no deletion: one notice, as before.
func TestCoordinatorMapFailureNoticeOnceForTwoFailedRuns(t *testing.T) {
	ctx, runs := coordinatorCountFixture(t, map[string]int{"in/twice-a.csv": 1, "in/twice-b.csv": 1})
	notices := failedNotices(t)
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, noticedMap("req-twice", "in/twice-a.csv", "in/twice-b.csv"), ""); err != nil {
		t.Fatal(err)
	}
	r := runs()
	fail(t, ctx, r[0])
	fail(t, ctx, r[1])
	if n := notices(); n != 1 {
		t.Errorf("the map sent %d failure notices, want 1", n)
	}
	if locked, _, _ := mapLocked(t, ctx, "req-twice"); !locked {
		t.Error("the failed map's lock was not taken")
	}
}

// Runs of a map that fail at once: one notice. The map's change to failed is
// one row's update, so only one of them makes it.
func TestCoordinatorMapFailureNoticeOnceForConcurrentFailures(t *testing.T) {
	keys := map[string]int{}
	files := []string{}
	for _, f := range []string{"a", "b", "c", "d", "e", "f"} {
		keys["in/race-"+f+".csv"] = 1
		files = append(files, "in/race-"+f+".csv")
	}
	ctx, runs := coordinatorCountFixture(t, keys)
	notices := failedNotices(t)
	if err := ctx.RegisterSchemaEvent(ctx.Dbpool, noticedMap("req-race", files...), ""); err != nil {
		t.Fatal(err)
	}
	r := runs()
	var wg sync.WaitGroup
	for _, k := range r {
		wg.Add(1)
		go func(k int) {
			defer wg.Done()
			if err := failRun(ctx, k); err != nil {
				t.Error(err)
			}
		}(k)
	}
	wg.Wait()
	if n := notices(); n != 1 {
		t.Errorf("%d runs failing at once sent %d failure notices, want 1", len(r), n)
	}
}
