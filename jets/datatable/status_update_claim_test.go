// Two status updates of one run, and a loader run recorded from its execution's end.
//
// The status write is a claim (claimStatus, status_update.go): of the run's own status update
// and the one its execution's status change event makes, running at once, one records the
// run and the other records nothing. And a loader run recorded from the event takes the path
// its own failed status update takes (StatusUpdate.recoverLoaderEnv).
//
// Needs JETS_TEST_DSN; skipped otherwise.
package datatable

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// executionEndUpdate is the status update the Lambda makes from the event of run peKey's
// execution ending with status (TIMED_OUT or ABORTED), whose file key is fileKey.
func executionEndUpdate(t *testing.T, pool *pgxpool.Pool, peKey int, status, fileKey string) *StatusUpdate {
	t.Helper()
	input := cpipesInput(peKey)
	input["errorUpdate"].(map[string]any)["file_key"] = fileKey
	args, failure, err := StatusUpdateArgumentsFromExecutionEvent(executionEvent(t, status, input))
	if err != nil {
		t.Fatal(err)
	}
	return &StatusUpdate{
		Status:                   args["-status"].(string),
		CpipesMode:               args["cpipesMode"] != nil,
		NotifyApiGatewayOverride: args["notify_api_gateway_override"].(string),
		Dbpool:                   pool,
		PeKey:                    peKey,
		FileKey:                  args["file_key"].(string),
		FailureDetails:           failure.Details,
		FailureClass:             failure.Class,
		FailureSource:            failure.Source,
		OnlyIfSubmitted:          true,
	}
}

// ownUpdate is the run's own status update, from its state machine's last task.
func ownUpdate(pool *pgxpool.Pool, peKey int, sessionId, status string) *StatusUpdate {
	return &StatusUpdate{
		CpipesMode: true,
		CpipesEnv:  map[string]any{"$SESSIONID": sessionId},
		Dbpool:     pool,
		PeKey:      peKey,
		Status:     status,
		FileKey:    "in/example.csv",
	}
}

// syncFailedRunMetrics is recordFailedRunMetrics for writers on several goroutines.
func syncFailedRunMetrics(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var written []string
	saved := putFailedRunMetric
	putFailedRunMetric = func(name string) error {
		mu.Lock()
		defer mu.Unlock()
		written = append(written, name)
		return nil
	}
	t.Cleanup(func() { putFailedRunMetric = saved })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), written...)
	}
}

// runOutcome is what a run's status updates recorded: its status and failure source, and how
// many rows of cpipes_execution_status_details its session has, which the status update that
// records the run writes once per step, after the status.
type runOutcome struct {
	status, source string
	stepRows       int
}

func readRunOutcome(t *testing.T, pool *pgxpool.Pool, peKey int, sessionId string) runOutcome {
	t.Helper()
	ctx := context.Background()
	var o runOutcome
	var source *string
	if err := pool.QueryRow(ctx, `SELECT status, failure_source FROM jetsapi.pipeline_execution_status
		WHERE key = $1`, peKey).Scan(&o.status, &source); err != nil {
		t.Fatal(err)
	}
	if source != nil {
		o.source = *source
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jetsapi.cpipes_execution_status_details
		WHERE session_id = $1`, sessionId).Scan(&o.stepRows); err != nil {
		t.Fatal(err)
	}
	return o
}

// postedNotices counts the completion and failure notifications sent while the test runs.
func postedNotices(t *testing.T) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
	}))
	t.Cleanup(server.Close)
	t.Setenv("CPIPES_STATUS_NOTIFICATION_ENDPOINT", server.URL)
	t.Setenv("CPIPES_FAILED_NOTIFICATION_JSON", `{"outcome": "failed"}`)
	t.Setenv("CPIPES_COMPLETED_NOTIFICATION_JSON", `{"outcome": "completed"}`)
	return &n
}

// withStatusClaimHook sets statusClaimHook for the test.
func withStatusClaimHook(t *testing.T, hook func(ca *StatusUpdate)) {
	t.Helper()
	statusClaimHook = hook
	t.Cleanup(func() { statusClaimHook = nil })
}

// The race, in each order: first reaches its status write and waits there while second runs
// to its end, then first writes. The second, the first to write, records the run; the first
// records nothing: not its status, not the failed-run metric, not the steps, and it sends no
// notification. The run's own update notifies; the event's, no_notifications, does not.
func TestTwoStatusUpdatesOfOneRunRecordItOnce(t *testing.T) {
	pool := widenedTestPool(t, manifestRunTables...)
	withNoManifestUpload(t)
	withFailedRunMetricNames(t)

	for _, c := range []struct {
		name                     string
		endIsFirst               bool
		want                     runOutcome
		wantMetrics, wantNotices int
	}{
		// The execution timed out while the run's own update ran, which wrote first.
		{"the run's own update writes first", true, runOutcome{"completed", "", 1}, 0, 1},
		// The run's own update was still reading when the event's update wrote.
		{"the execution end writes first", false, runOutcome{"failed", FailureSourceExecutionStatus, 1}, 1, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			metrics := syncFailedRunMetrics(t)
			notices := postedNotices(t)
			sessionId := "claim-" + caseId(c.name)
			peKey := seedRun(t, pool, sessionId, []string{"completed"})
			end := executionEndUpdate(t, pool, peKey, "TIMED_OUT", "in/example.csv")
			own := ownUpdate(pool, peKey, sessionId, "completed")
			first, second := own, end
			if c.endIsFirst {
				first, second = end, own
			}

			reached, release := make(chan struct{}), make(chan struct{})
			withStatusClaimHook(t, func(ca *StatusUpdate) {
				if ca == first {
					close(reached)
					<-release
				}
			})
			firstErr := make(chan error, 1)
			go func() { firstErr <- first.CoordinateWork() }()
			<-reached
			if err := second.CoordinateWork(); err != nil {
				t.Fatalf("the second status update: %v", err)
			}
			close(release)
			if err := <-firstErr; err != nil {
				t.Fatalf("the first status update: %v", err)
			}

			if got := readRunOutcome(t, pool, peKey, sessionId); got != c.want {
				t.Errorf("recorded %+v, want %+v", got, c.want)
			}
			if got := metrics(); len(got) != c.wantMetrics {
				t.Errorf("wrote the metrics %v, want %d", got, c.wantMetrics)
			}
			if got := notices.Load(); int(got) != c.wantNotices {
				t.Errorf("sent %d notifications, want %d", got, c.wantNotices)
			}
		})
	}
}

// The same two updates let loose at once, many times: each run is recorded once, by one of
// them, whichever it is. Run it under -race too.
func TestTwoStatusUpdatesAtOnce(t *testing.T) {
	pool := widenedTestPool(t, manifestRunTables...)
	withNoManifestUpload(t)
	withFailedRunMetricNames(t)

	const runs = 20
	wins := map[string]int{}
	for i := range runs {
		metrics := syncFailedRunMetrics(t)
		sessionId := fmt.Sprintf("claim-at-once-%d", i)
		peKey := seedRun(t, pool, sessionId, []string{"completed"})
		updates := []*StatusUpdate{
			executionEndUpdate(t, pool, peKey, "ABORTED", "in/example.csv"),
			ownUpdate(pool, peKey, sessionId, "completed"),
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, len(updates))
		for j, u := range updates {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs[j] = u.CoordinateWork()
			}()
		}
		close(start)
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("run %d: %v", i, err)
			}
		}
		got := readRunOutcome(t, pool, peKey, sessionId)
		switch {
		case got == runOutcome{"completed", "", 1} && len(metrics()) == 0:
			wins["own"]++
		case got == runOutcome{"failed", FailureSourceExecutionStatus, 1} && len(metrics()) == 1:
			wins["end"]++
		default:
			t.Errorf("run %d recorded %+v and wrote the metrics %v: want one update's outcome alone", i, got, metrics())
		}
	}
	t.Logf("of %d runs, recorded by %v", runs, wins)
}

// The run's own update records over a run the sweep marked timed_out, as it always did, and
// records nothing over a run already completed or failed.
func TestTheRunsOwnUpdateClaimsAnUnrecordedRun(t *testing.T) {
	pool := widenedTestPool(t, manifestRunTables...)
	ctx := context.Background()
	withNoManifestUpload(t)
	withFailedRunMetricNames(t)

	for _, c := range []struct {
		before, want string
	}{
		{"submitted", "failed"},
		{"timed_out", "failed"},
		{"completed", "completed"},
		{"failed", "failed"},
	} {
		t.Run(c.before, func(t *testing.T) {
			metrics := syncFailedRunMetrics(t)
			sessionId := "claim-own-" + c.before
			peKey := seedRun(t, pool, sessionId, []string{"failed"})
			if _, err := pool.Exec(ctx, `UPDATE jetsapi.pipeline_execution_status
				SET status = $1, failure_details = 'as it was' WHERE key = $2`, c.before, peKey); err != nil {
				t.Fatal(err)
			}
			if err := ownUpdate(pool, peKey, sessionId, "failed").CoordinateWork(); err != nil {
				t.Fatalf("CoordinateWork: %v", err)
			}
			var status, details string
			if err := pool.QueryRow(ctx, `SELECT status, failure_details FROM jetsapi.pipeline_execution_status
				WHERE key = $1`, peKey).Scan(&status, &details); err != nil {
				t.Fatal(err)
			}
			recorded := c.before == "submitted" || c.before == "timed_out"
			if status != c.want || (details == "as it was") == recorded {
				t.Errorf("a run %s is now %s, %q; want %s, recorded %v", c.before, status, details, c.want, recorded)
			}
			if n := len(metrics()); (n == 1) != recorded || n > 1 {
				t.Errorf("wrote %d metrics, want one if recorded (%v)", n, recorded)
			}
		})
	}
}

// A loader run whose execution timed out takes the path its own failed status update
// takes: the loader's failed-run metric, its input_loader_status row recorded failed with
// the failure details, and the loaded file registered. The event carries no cpipes env, so
// the loader's is read from the run's schema provider, where startLoader put it.
func TestALoaderRunsExecutionEndIsALoaderFailure(t *testing.T) {
	pool := widenedTestPool(t, originSessionTables...)
	ctx := context.Background()
	withNoManifestUpload(t)
	withFailedRunMetricNames(t)
	metrics := syncFailedRunMetrics(t)

	const originSession = "1762500000091"
	// A worker finished before the execution timed out, which input_loader_status's counts
	// are read from (cpipes_execution_status_details).
	load, _ := newLoadStatusUpdate(t, pool, "execution-end", "failed", []string{"completed", "in progress"}, originSession)
	ilKey := load.CpipesEnv["$INPUT_LOADER_STATUS_KEY"]
	// The schema event startLoader registers, as the run's main input carries it.
	provider, err := json.Marshal(map[string]any{"type": "default", "env": load.CpipesEnv})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE jetsapi.input_registry SET schema_provider_json = $1
		WHERE key = (SELECT main_input_registry_key FROM jetsapi.pipeline_execution_status WHERE key = $2)`,
		string(provider), load.PeKey); err != nil {
		t.Fatal(err)
	}

	end := executionEndUpdate(t, pool, load.PeKey, "TIMED_OUT", load.FileKey)
	if end.CpipesEnv != nil {
		t.Fatalf("the event's status update carries a cpipes env %v, want none", end.CpipesEnv)
	}
	if err := end.CoordinateWork(); err != nil {
		t.Fatalf("CoordinateWork: %v", err)
	}

	if got := metrics(); len(got) != 1 || got[0] != "autoLoaderFailedTwo" {
		t.Errorf("wrote %v, want [autoLoaderFailedTwo]", got)
	}
	var status, errMessage string
	var loadCount int
	if err := pool.QueryRow(ctx, `SELECT status, error_message, load_count FROM jetsapi.input_loader_status
		WHERE key = $1`, ilKey).Scan(&status, &errMessage, &loadCount); err != nil {
		t.Fatalf("input_loader_status: %v", err)
	}
	if status != "failed" || !strings.Contains(errMessage, "timed out") || !strings.Contains(errMessage, testExecutionArn) ||
		loadCount != 10 {
		t.Errorf("input_loader_status %q, %q, load_count %d; want failed, the failure details, 10", status, errMessage,
			loadCount)
	}
	if files := readFileRegistrations(t, pool, originSession); len(files) != 1 || files[0].fileKey != load.FileKey {
		t.Errorf("input_registry rows of the origin session %+v, want the loaded file", files)
	}

	// A run that is not a loader run, whose schema provider has an env of its own, is
	// recorded as before: the server's metric.
	metrics = syncFailedRunMetrics(t)
	other := seedRun(t, pool, "execution-end-not-a-load", []string{"completed"})
	if _, err := pool.Exec(ctx, `UPDATE jetsapi.input_registry SET schema_provider_json = '{"env": {"$CLIENT": "acme"}}'
		WHERE key = (SELECT main_input_registry_key FROM jetsapi.pipeline_execution_status WHERE key = $1)`,
		other); err != nil {
		t.Fatal(err)
	}
	notALoad := executionEndUpdate(t, pool, other, "ABORTED", "in/example.csv")
	if err := notALoad.CoordinateWork(); err != nil {
		t.Fatalf("CoordinateWork: %v", err)
	}
	if got := metrics(); len(got) != 1 || got[0] != "autoServerFailedTwo" || notALoad.CpipesEnv != nil {
		t.Errorf("wrote %v with cpipes env %v, want [autoServerFailedTwo] and none", got, notALoad.CpipesEnv)
	}
}
