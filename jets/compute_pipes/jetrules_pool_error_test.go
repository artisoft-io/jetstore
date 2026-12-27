package compute_pipes_test

// A jetrules step whose workers fail, on the C++ engine over a compiled copy of
// test_ws, in a child process as TestExecuteRulesCharacterisation is. Run it with
// -count=1.
//
// The step is driven as the fan-out drives it: Apply for each bundle, then
// Finally, which waits for the pool. Each worker that fails reports its error to
// the pool's result collector. Until 2026-12-19 the collector stopped reading at
// the first error, so a second worker that failed blocked for ever on its
// report: the pool never finished, Finally never returned, the step's output and
// error channels were never closed, and their table writers held their COPY open
// until the Lambda timed out. A bundle whose input row is typed with a class that
// has no columns fails every worker that receives one, so a pool of more than one
// worker reached it on the first bundles.

import (
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/artisoft-io/jetstore/jets/compute_pipes"
	"github.com/artisoft-io/jetstore/jets/errorcode"
	"github.com/artisoft-io/jetstore/jets/workspace"
)

const poolErrorHomeEnv = "JETS_JETRULES_POOL_ERROR_TEST_HOME"

// poolStepTimeout is how long Finally may take. A failing step finishes in well
// under a second; the hang it guards against never finishes.
const poolStepTimeout = 20 * time.Second

func TestJetrulesPoolWorkerErrorFailsTheStep(t *testing.T) {
	if os.Getenv(poolErrorHomeEnv) == "" {
		rerunOverScratchTestWs(t, poolErrorHomeEnv)
		return
	}
	if out, err := workspace.CompileWorkspace(nil, "test_ws", "pe1",
		workspace.SkipAssetValidation("jetrules pool error test: test_ws has no user flows")); err != nil {
		t.Fatalf("compiling the scratch test_ws: %v\n%s", err, out)
	}

	// The error assertInputRow returns for a row typed with a class that has no
	// columns in the step's input.
	const wantErr = "no columns found for rdf:type xr:NoColumns"

	t.Run("assertion_error_in_every_bundle", func(t *testing.T) {
		for _, poolSize := range []int{1, 2, 8} {
			s := runPoolStep(t, poolSize, 200, func(int) string { return "xr:NoColumns" })
			s.assertFailed(t, poolSize, wantErr)
		}
	})

	// One bad bundle among good ones: the step fails as well, and stops. The
	// bundles after the failure are not run: before 2026-12-19 the step went on
	// handing them to its idle workers half the time, and they ran.
	//
	// The bundles after the bad one are handed to the step only once it has
	// failed (failAfter), so which bundles were handed out before the failure is
	// fixed rather than a matter of timing. Until December 2026 they were handed
	// at once and the bound allowed one bundle per other worker and one queued;
	// a worker that finished a good bundle while the bad one was still failing
	// took another, and the bound failed a few runs in a hundred.
	t.Run("assertion_error_in_one_bundle", func(t *testing.T) {
		const poolSize, bad, n = 8, 37, 200
		s := runPoolStep(t, poolSize, n, func(i int) string {
			if i == bad {
				return "xr:NoColumns"
			}
			return "xr:Case"
		}, failAfter(bad))
		s.assertFailed(t, poolSize, wantErr)
		if s.failureNotSeen {
			t.Fatalf("done was not closed within %v of handing out the bad bundle", poolStepTimeout)
		}
		// At most the bundles handed out before the failure: those up to the bad
		// one. Every bundle after it is handed to a step that has failed, and
		// none of those may run.
		if max := bad + 1; s.sessions > int64(max) {
			t.Errorf("%d bundles were run, want at most %d: the step went on after it failed", s.sessions, max)
		}
		if s.handed != n {
			t.Errorf("%d bundles were handed to the step, want all %d", s.handed, n)
		}
	})

	// The normal path: every bundle is extracted and the step does not fail.
	t.Run("no_error", func(t *testing.T) {
		const n = 60
		s := runPoolStep(t, 8, n, func(int) string { return "xr:Case" })
		if s.timedOut {
			t.Fatalf("Finally did not return within %v", poolStepTimeout)
		}
		if s.doneClosed {
			t.Errorf("done was closed on a step without errors")
		}
		if s.result.Err != nil || len(s.errChErrs) > 0 {
			t.Errorf("errors %v and %v, want none", s.result.Err, s.errChErrs)
		}
		if s.result.ReteSessionCount != n || s.cases != n {
			t.Errorf("rete sessions %d and xr:Case rows %d, want %d of each", s.result.ReteSessionCount, s.cases, n)
		}
		if got, ok := s.rowErrors.Errors(); !ok || got != 0 {
			t.Errorf("errors_count is %d, %v; want 0", got, ok)
		}
		if got, ok := s.rowErrors.Rejected(); !ok || got != 0 {
			t.Errorf("rejected_records_count is %d, %v; want 0", got, ok)
		}
	})

	// Every worker stops writing rows at max_error_count, and the node's count
	// goes on: all the errors of all the workers, by code too. Run it with -race.
	t.Run("errors_beyond_max_error_count", func(t *testing.T) {
		const n, poolSize, maxErrorCount = 80, 4, 2
		s := runPoolStep(t, poolSize, n, func(int) string { return "xr:Case" },
			withMaxErrorCount(maxErrorCount), withModes(func(i int) string {
				return []string{"ok", "exception", "endless", "two_texts", "two_amounts", "runaway", "exception", "exception"}[i%8]
			}))
		if s.timedOut || s.doneClosed {
			t.Fatalf("the step did not end normally: %+v", s)
		}
		if got, ok := s.rowErrors.Errors(); !ok || got != 70 {
			t.Errorf("errors_count is %d, %v; want 70", got, ok)
		}
		compute_pipes.CheckCodeTotalsForTest(t, s.rowErrors, map[string]int64{
			errorcode.UncataloguedCode("jetrules"): 30, errorcode.CodeMaxLoopReached: 10,
			errorcode.CodeMultipleTextValues: 10, errorcode.CodeMultipleValuesNull: 10,
			errorcode.CodeExecuteRulesError: 10})
		if s.errorRows > poolSize*maxErrorCount {
			t.Errorf("%d process_errors rows, want at most %d", s.errorRows, poolSize*maxErrorCount)
		}
	})

	// A worker that fails reports no count of its own; the errors it had met are
	// in the node's.
	t.Run("errors_before_a_failure", func(t *testing.T) {
		const bad = 5
		s := runPoolStep(t, 1, 10, func(i int) string {
			if i == bad {
				return "xr:NoColumns"
			}
			return "xr:Case"
		}, failAfter(bad), withModes(func(int) string { return "exception" }))
		s.assertFailed(t, 1, wantErr)
		if got, ok := s.rowErrors.Errors(); !ok || got != bad {
			t.Errorf("errors_count is %d, %v; want %d", got, ok, bad)
		}
	})
}

// poolStep is what one run of the step reported.
type poolStep struct {
	timedOut   bool
	result     compute_pipes.JetrulesWorkerResult
	results    int
	errChErrs  []error
	doneClosed bool
	cases      int
	// sessions is the number of bundles run: the rdf sessions opened.
	sessions int64
	// handed is the number of bundles handed to the step (Apply).
	handed int
	// failureNotSeen says that, with failAfter, done was not closed in time
	// after the bad bundle was handed out.
	failureNotSeen bool
	// errorRows is the number of process_errors rows written
	errorRows int
	rowErrors *compute_pipes.RowErrorCounts
}

// poolStepOption changes how runPoolStep hands out its bundles.
type poolStepOption func(*poolStepOptions)

type poolStepOptions struct {
	// failAfter is the bundle after which runPoolStep waits for the step to
	// fail (done closed) before handing out the next one; -1 for none.
	failAfter int
	// mode is each bundle's xr:mode, "ok" when nil
	mode func(i int) string
	// maxErrorCount is the step's max_error_count
	maxErrorCount int
}

// withModes gives bundle i the xr:mode mode(i).
func withModes(mode func(i int) string) poolStepOption {
	return func(o *poolStepOptions) { o.mode = mode }
}

// withMaxErrorCount sets the step's max_error_count, 20 without it.
func withMaxErrorCount(n int) poolStepOption {
	return func(o *poolStepOptions) { o.maxErrorCount = n }
}

// failAfter makes runPoolStep wait, once bundle i is handed out, for the step
// to fail before handing out the rest: the bundles after i then reach a step
// that has failed, whatever the workers' timing.
func failAfter(i int) poolStepOption {
	return func(o *poolStepOptions) { o.failAfter = i }
}

// countingEngine counts the rdf sessions the engine opens, one per bundle run.
type countingEngine struct {
	compute_pipes.JetRuleEngine
	sessions *atomic.Int64
}

func (e countingEngine) NewRdfSession() (compute_pipes.JetRdfSession, error) {
	e.sessions.Add(1)
	return e.JetRuleEngine.NewRdfSession()
}

// runPoolStep runs nbundles bundles of one xr:Case input row each through a
// jetrules step of poolSize workers, the row of bundle i typed rdfType(i).
func runPoolStep(t *testing.T, poolSize, nbundles int, rdfType func(i int) string,
	opts ...poolStepOption) *poolStep {
	t.Helper()
	o := poolStepOptions{failAfter: -1, maxErrorCount: 20, mode: func(int) string { return "ok" }}
	for _, opt := range opts {
		opt(&o)
	}
	sessions := new(atomic.Int64)
	engine := countingEngine{JetRuleEngine: buildEngine(t, executeRulesRuleFile), sessions: sessions}
	done := make(chan struct{})
	// The node's error channel has the capacity of cpCtx.ErrCh.
	errCh := make(chan error, 1000)
	builder := compute_pipes.NewBuilderContextForTest(1, "pool-error-test", nil)
	builder.SetDoneForTest(done, errCh)
	rowErrors := builder.CountRowErrorsForTest()

	config := &compute_pipes.JetrulesSpec{
		PoolSize:            poolSize,
		OnError:             compute_pipes.OnErrorPassThrough,
		MaxErrorCount:       o.maxErrorCount,
		ProcessName:         executeRulesRuleFile,
		CurrentSourcePeriod: 1,
	}
	errCols := make(map[string]int)
	for i, c := range errorColumns {
		errCols[c] = i
	}
	errorOut := &compute_pipes.OutputChannel{
		Name:    "process_errors",
		Channel: make(chan []any, nbundles),
		Columns: &errCols,
		Config:  &compute_pipes.ChannelSpec{Name: "process_errors", Columns: errorColumns},
	}
	caseCh := make(chan []any, nbundles)
	outputs := []*compute_pipes.JetrulesOutputChan{{
		ClassName: "xr:Case",
		OutputCh: &compute_pipes.OutputChannel{
			Name: "cases", Channel: caseCh,
			Config: &compute_pipes.ChannelSpec{Name: "cases", ClassName: "xr:Case",
				Columns: []string{"jets:key", "xr:mode", "xr:result", "xr:amount"}},
		},
	}}
	source := &compute_pipes.InputChannel{Name: "input", HasGroupedRows: true}
	rdfType2Columns := map[string][]string{"xr:Case": caseInputColumns}
	resCh := make(chan compute_pipes.JetrulesWorkerResult, 10)

	mgr := builder.NewJrPoolManager(config, source, rdfType2Columns, engine, errorOut, outputs, resCh, nil)
	pipe := compute_pipes.NewJetrulesPipeForTest(mgr, done)

	s := &poolStep{rowErrors: rowErrors}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for i := range nbundles {
			bundle := []any{[]any{"case-" + strconv.Itoa(i), []any{rdfType(i)}, nil, o.mode(i)}}
			if err := pipe.Apply(&bundle); err != nil {
				t.Errorf("Apply: %v", err)
			}
			s.handed++
			if i == o.failAfter {
				select {
				case <-done:
				case <-time.After(poolStepTimeout):
					s.failureNotSeen = true
				}
			}
		}
		pipe.Finally()
	}()

	select {
	case <-finished:
	case <-time.After(poolStepTimeout):
		s.timedOut = true
		return s
	}
	// The collector sends one result and closes its channel.
	for r := range resCh {
		s.results++
		s.result.ReteSessionCount += r.ReteSessionCount
		s.result.ErrorsCount += r.ErrorsCount
		if r.Err != nil && s.result.Err == nil {
			s.result.Err = r.Err
		}
	}
	for len(errCh) > 0 {
		s.errChErrs = append(s.errChErrs, <-errCh)
	}
	select {
	case <-done:
		s.doneClosed = true
	default:
	}
	s.cases = len(caseCh)
	s.errorRows = len(errorOut.Channel)
	s.sessions = sessions.Load()
	return s
}

// assertFailed checks that the step finished, failed with wantErr in its result
// and on the error channel, and closed done.
func (s *poolStep) assertFailed(t *testing.T, poolSize int, wantErr string) {
	t.Helper()
	if s.timedOut {
		t.Fatalf("pool_size %d: Finally did not return within %v: the step hangs on a worker error",
			poolSize, poolStepTimeout)
	}
	if s.results != 1 {
		t.Errorf("pool_size %d: %d results from the pool, want one", poolSize, s.results)
	}
	if s.result.Err == nil || !strings.Contains(s.result.Err.Error(), wantErr) {
		t.Errorf("pool_size %d: pool result error %v, want one containing %q", poolSize, s.result.Err, wantErr)
	}
	if len(s.errChErrs) == 0 || !strings.Contains(s.errChErrs[0].Error(), wantErr) {
		t.Errorf("pool_size %d: error channel %v, want the error", poolSize, s.errChErrs)
	}
	if len(s.errChErrs) > poolSize {
		t.Errorf("pool_size %d: %d errors on the error channel, want at most one per worker", poolSize, len(s.errChErrs))
	}
	if !s.doneClosed {
		t.Errorf("pool_size %d: done is not closed", poolSize)
	}
}
