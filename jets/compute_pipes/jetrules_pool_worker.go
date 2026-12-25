package compute_pipes

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"math/big"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
	"github.com/artisoft-io/jetstore/jets/utils"
)

// Worker to perform jetrules execute rules function

type JrPoolWorker struct {
	config                   *JetrulesSpec
	source                   *InputChannel
	rdfType2Columns          map[string][]string
	multiValueDataProperties map[string]bool
	column2RdfType           map[string]string
	ruleEngine               JetRuleEngine
	errorCount               int
	nbrReteSessionsSaved     int
	errorOutputCh            *OutputChannel
	outputChannels           []*JetrulesOutputChan
	done                     chan struct{}
	errCh                    chan error
	builderContext           *BuilderContext
	// groupingKey computes the domain key of a session's input, nil when the
	// input has none (see jetrulesGroupingDomainKey).
	groupingKey *HashEvaluator
	// stats counts the optimizer's statistics after each rule set when the step's
	// optimizer_statistics is on; nil otherwise. statsSession collects the
	// running bundle's, committed only when the bundle ends without failing.
	stats        *OptimizerStats
	statsSession *OptimizerStatsSession
	// The keys of the rete session running, which its error rows carry (setSessionKeys).
	sessionGroupingKey sql.NullString
	sessionRowJetsKey  sql.NullString
	// rejected are the entities the running session's rules rejected, true once
	// reported; nil when there are none (jetrules_rejections.go).
	rejected map[any]bool
}

func (ctx *BuilderContext) NewJrPoolWorker(config *JetrulesSpec, source *InputChannel, rdfType2Columns map[string][]string,
	re JetRuleEngine, errorOutputCh *OutputChannel, outputChannels []*JetrulesOutputChan,
	done chan struct{}, errCh chan error) *JrPoolWorker {

	mvProperties, column2RdfType := outputChannelProperties(outputChannels)

	// log.Println("New Pool Worker Created")
	return &JrPoolWorker{
		config:                   config,
		source:                   source,
		ruleEngine:               re,
		errorOutputCh:            errorOutputCh,
		outputChannels:           outputChannels,
		done:                     done,
		errCh:                    errCh,
		rdfType2Columns:          rdfType2Columns,
		multiValueDataProperties: mvProperties,
		column2RdfType:           column2RdfType,
		builderContext:           ctx,
		groupingKey:              ctx.newJetrulesGroupingKey(source),
	}
}

// outputChannelProperties is what extraction reads about the output channels'
// classes: the multi-value properties, to ensure proper cardinality, and each
// property's rdf type.
func outputChannelProperties(outputChannels []*JetrulesOutputChan) (map[string]bool, map[string]string) {
	mvProperties := make(map[string]bool)
	var column2RdfType map[string]string
	for _, outChannel := range outputChannels {
		pm, err := GetMultiValueDataProperties(outChannel.ClassName)
		if err != nil {
			log.Println("Error getting multi-value data properties for class", outChannel.ClassName, ":", err)
			continue
		}
		for _, prop := range pm {
			mvProperties[prop] = true
		}
		p2t, err := GetDataPropertyRdfType(outChannel.ClassName)
		if err != nil {
			log.Println("Error getting data property RDF types for class", outChannel.ClassName, ":", err)
			continue
		}
		if column2RdfType == nil {
			column2RdfType = p2t
		} else {
			maps.Copy(column2RdfType, p2t)
		}
	}
	if column2RdfType == nil {
		column2RdfType = make(map[string]string)
	}
	return mvProperties, column2RdfType
}

// ExtractClass is one class a SessionExtractor extracts, as a jetrules output
// channel names it: the class and the channel's columns, which a pipeline takes
// from the class's domain properties (GetDomainProperties) followed by the
// channel spec's own columns.
type ExtractClass struct {
	ClassName string
	Columns   []string
}

// SessionExtractor extracts the entities of a list of classes from rdf sessions
// through the pipeline's own extraction, extractSessionData, as executeRules does
// once a session's rules have run. It is built once and used for many sessions,
// as a pool worker is: what NewJrPoolWorker prepares (the classes' multi-value
// properties and rdf types) is prepared once, and each class's rows go to an
// output channel read by a goroutine that lives as long as the extractor, as a
// pipeline's downstream pipe does. Extract therefore costs the extraction and
// the channel sends, and nothing that a pipeline pays once per worker.
//
// Two things a pipeline does are left out, and both are outside the rules: the
// output channel's column evaluators (constant columns such as session_id, set
// by the transformation's columns), and the error channel, so a property with
// several values is logged and counted but reported nowhere.
//
// It is for the rules_bench command (jets/cmds/rules_bench); no pipeline calls
// it. One extractor serves one goroutine at a time, as a pool worker does.
type SessionExtractor struct {
	worker  *JrPoolWorker
	drains  []chan []any
	flushed []chan int
	done    sync.WaitGroup
}

// NewSessionExtractor prepares the extraction of classes. emit, when not nil,
// receives every row, on the class's drain goroutine. Close releases the
// goroutines.
func NewSessionExtractor(config *JetrulesSpec, classes []ExtractClass, emit func(className string, row []any)) *SessionExtractor {
	outputChannels := make([]*JetrulesOutputChan, 0, len(classes))
	for _, c := range classes {
		outputChannels = append(outputChannels, &JetrulesOutputChan{
			ClassName:         c.ClassName,
			JrColumnEncodings: map[string]*JrSpecialColumnEncoding{},
			OutputCh: &OutputChannel{
				Name:   c.ClassName,
				Config: &ChannelSpec{Name: c.ClassName, ClassName: c.ClassName, Columns: c.Columns},
			},
		})
	}
	mvProperties, column2RdfType := outputChannelProperties(outputChannels)
	x := &SessionExtractor{
		worker: &JrPoolWorker{
			config:                   config,
			outputChannels:           outputChannels,
			done:                     make(chan struct{}),
			multiValueDataProperties: mvProperties,
			column2RdfType:           column2RdfType,
		},
	}
	for _, outChannel := range outputChannels {
		ch := make(chan []any, 1)
		flushed := make(chan int)
		outChannel.OutputCh.Channel = ch
		x.drains = append(x.drains, ch)
		x.flushed = append(x.flushed, flushed)
		x.done.Add(1)
		go func(className string) {
			defer x.done.Done()
			n := 0
			for row := range ch {
				// A nil row is Extract's end-of-session mark: extractSessionData
				// never sends one.
				if row == nil {
					flushed <- n
					n = 0
					continue
				}
				if emit != nil {
					emit(className, row)
				}
				n++
			}
		}(outChannel.ClassName)
	}
	return x
}

// Extract extracts every class from rdfSession and returns the number of rows
// extracted per class, once each class's drain goroutine has received them all.
func (x *SessionExtractor) Extract(rdfSession JetRdfSession) (map[string]int, error) {
	counts := make(map[string]int, len(x.drains))
	x.worker.findRejections(rdfSession)
	for i, outChannel := range x.worker.outputChannels {
		err := x.worker.extractSessionData(rdfSession, outChannel, outChannel.OutputCh.Config)
		x.drains[i] <- nil
		counts[outChannel.ClassName] = <-x.flushed[i]
		if err != nil {
			return counts, fmt.Errorf("while extracting entities of class %s: %v", outChannel.ClassName, err)
		}
	}
	return counts, nil
}

// Close stops the drain goroutines and waits for them.
func (x *SessionExtractor) Close() {
	for _, ch := range x.drains {
		close(ch)
	}
	x.done.Wait()
}

func (ctx *JrPoolWorker) DoWork(mgr *JrPoolManager, resultCh chan JetrulesWorkerResult) {
	var count int64
	var err error
	for task := range mgr.WorkersTaskCh {
		// Once the step has failed, the bundles still handed to the pool are
		// drained, not run: until 2026-12-19 they ran, as Apply goes on handing a
		// bundle to an idle worker half the time once done is closed (a select
		// between two ready cases).
		select {
		case <-ctx.done:
			continue
		default:
		}
		err = ctx.executeRules(&task, resultCh)
		if err != nil {
			return
		}
		count += 1
	}
	select {
	case resultCh <- JetrulesWorkerResult{
		ReteSessionCount: count,
		ErrorsCount:      int64(ctx.errorCount),
	}:
	case <-ctx.done:
		log.Println("jetrules pool worker interrupted")
	}
}

// Perform jetrules execute rules
// errorOutputCh to collect rule errors / exception to write to process_errors table:
//   - rete session triples saved
//   - BAD ROW via ExecuteRules() returned error
//   - error: max loop reached
//   - Rete Session Has Rule Exception
//
// The rule loop itself is RunRuleSets, which the rules unit-test harness calls
// too. What stays here is what belongs to a pipeline: asserting a bundle from
// the input channel, reporting each failure to the error channel as the rule
// set that raised it ends, the on_error policy, extracting the output, and
// closing done on error.
func (ctx *JrPoolWorker) executeRules(inputRecords *[]any,
	resultCh chan JetrulesWorkerResult) (err error) {
	// Create a rdf session for input and execute rules on that session
	// Steps to do here
	// 	- Create the rdf session
	//	- Assert current source period to meta graph (done in NewJetrulesTransformationPipe)
	//	- Assert the input records to rdf session
	//	- Assert rule config to meta graph from the pipeline configuration (done in NewJetrulesTransformationPipe)
	//	- For each ruleset, create a rete session and execute_rules (RunRuleSets)

	defer func() {
		// Catch the panic that might be generated downstream
		if r := recover(); r != nil {
			var buf strings.Builder
			err = fmt.Errorf("executeRules: recovered error: %v", r)
			buf.WriteString(err.Error())
			buf.WriteString("\n")
			buf.WriteString(string(debug.Stack()))
			cpErr := errors.New(buf.String())
			log.Println(cpErr)
			resultCh <- JetrulesWorkerResult{Err: cpErr}
			ctx.errCh <- cpErr
			closeDone(ctx.done)
		}
	}()

	// log.Println("*** Pool Worker == Entering executeRules")

	var cpErr error
	var outcome RuleSetsOutcome
	re := ctx.ruleEngine
	// The bundle's optimizer statistics, when the step counts them: collected by
	// reportRuleSet, committed at the end only if the bundle did not fail.
	ctx.statsSession = nil
	if ctx.stats != nil {
		ctx.statsSession = ctx.stats.NewSession()
	}
	// The engine's JetResources are created on first use, through the meta graph,
	// so they must exist before any rdf session opens (see RunRuleSets).
	re.JetResources()
	// The keys every error row of this session carries
	ctx.setSessionKeys(inputRecords)
	// Create the rdf session
	rdfSession, err := re.NewRdfSession()
	if err != nil {
		cpErr = fmt.Errorf("error: while creating new rdf session: %v", err)
		goto gotError
	}
	defer rdfSession.Release()

	outcome = RunRuleSets(rdfSession, re, &RuleSetsConfig{
		MaxLooping:   ctx.config.MaxLooping,
		IsDebug:      ctx.config.IsDebug,
		AfterRuleSet: ctx.reportRuleSet,
	}, func(rdfSession JetRdfSession) error {
		// Assert the input records to rdf session
		return assertInputRecords(ctx.config, ctx.source, ctx.rdfType2Columns, rdfSession, inputRecords)
	})
	if outcome.Err != nil {
		cpErr = outcome.Err
		goto gotError
	}
	if ctx.statsSession != nil && ctx.statsSession.Err() != nil {
		cpErr = ctx.statsSession.Err()
		goto gotError
	}
	// The bundle's statistics count only if it did not fail: no ExecuteRules error
	// (the vertex cap is one) and no jets:exception, as rules_bench -stats counts
	// a session. A bundle that reached max_looping counts, as there, so this is
	// before the on_error policy, whose drop would return before it. Every
	// failure after it goes to gotError, which ends the step, and a node whose
	// step has failed writes no partial.
	if ctx.statsSession != nil && outcome.ExecuteErr == nil && len(outcome.Exceptions) == 0 {
		if err = ctx.statsSession.Commit(); err != nil {
			cpErr = err
			goto gotError
		}
	}

	// // Print rdf session if in debug mode
	// // if isDebug {
	// 	log.Println("Execute Rules Completed")
	// 		//************************
	// 		log.Println("************************")
	// 		ctor = rdfSession.Find()
	// 		for !ctor.IsEnd() {
	// 			s := ctor.GetSubject()
	// 			p := ctor.GetPredicate()
	// 			o := ctor.GetObject()
	// 			log.Printf("triple: (%v, %v, %v)", s, p, o)
	// 			ctor.Next()
	// 		}
	// 		log.Println("************************")
	// // }

	// Apply the on_error policy when the record bundle failed rule execution
	if outcome.Failed() {
		switch ctx.config.OnError {
		case OnErrorDrop:
			// discard the bundle's output
			return
		case OnErrorFail:
			cpErr = fmt.Errorf("jetrules: record bundle failed rule execution (on_error: fail)")
			goto gotError
		}
	}

	// Extract data from the rdf session based on class names, less the entities
	// the rules rejected
	ctx.findRejections(rdfSession)
	for _, outChannel := range ctx.outputChannels {
		err = ctx.extractSessionData(rdfSession, outChannel, outChannel.OutputCh.Config)
		if err != nil {
			cpErr = fmt.Errorf(
				"while extraction entity from jetrules for class %s: %v",
				outChannel.ClassName, err)
			goto gotError
		}
	}

	// log.Println("*** Pool Worker == Done Extracting Session DATA")

	return

gotError:
	log.Println(cpErr)
	resultCh <- JetrulesWorkerResult{Err: cpErr}
	ctx.errCh <- cpErr
	closeDone(ctx.done)
	return cpErr
}

// countError counts one error, on the worker for max_error_count and on the node
// for its row's errors_count.
func (ctx *JrPoolWorker) countError() {
	ctx.errorCount++
	ctx.builderContext.countRowError()
}

// reportRuleSet reports one rule set's failures to the log and the error
// channel, in the order the loop meets them: the ExecuteRules error, the
// maximum loop count reached, then each jets:exception. It is RunRuleSets'
// AfterRuleSet, so it runs while the rule set's rete session is still open and
// a saved session holds the triples as they were when the rule set ended.
// Every failure counts toward max_error_count whether or not it is reported.
func (ctx *JrPoolWorker) reportRuleSet(rdfSession JetRdfSession, rs *RuleSetOutcome) {
	if ctx.statsSession != nil {
		ctx.statsSession.Count(rs.RuleSet, rdfSession)
	}
	if rs.ExecuteErr != nil {
		ctx.countError()
		switch {
		case ctx.errorCount <= ctx.config.MaxErrorCount:
			log.Printf("jetrules: ExecuteRules returned error: %v", rs.ExecuteErr)
			if ctx.errorOutputCh != nil {
				// report the rule error
				peRow := ctx.newProcessError()
				peRow.ErrorMessage = fmt.Sprintf("ExecuteRules returned error: %v", rs.ExecuteErr)
				peRow.write2Chan(ctx.errorOutputCh, ctx.done)
			}
		case ctx.errorCount == ctx.config.MaxErrorCount+1:
			log.Printf("jetrules: reached max_error_count (%d), stop reporting errors", ctx.config.MaxErrorCount)
		default:
			if ctx.config.IsDebug {
				log.Printf("jetrules: ExecuteRules returned error: %v", rs.ExecuteErr)
			}
		}
	}
	if rs.MaxLoopReached {
		// Looped til the end, something might be wrong
		ctx.countError()
		switch {
		case ctx.errorCount <= ctx.config.MaxErrorCount:
			log.Printf("jetrules: MAX LOOP REACHED, maxLooping is %d", rs.MaxLooping)
			if ctx.errorOutputCh != nil {
				peRow := ctx.newProcessError()
				peRow.ErrorMessage = fmt.Sprintf("MAX LOOP REACHED, maxLooping is %d", rs.MaxLooping)
				peRow.write2Chan(ctx.errorOutputCh, ctx.done)
			}
		case ctx.errorCount == ctx.config.MaxErrorCount+1:
			log.Printf("jetrules: reached max_error_count (%d), stop reporting errors", ctx.config.MaxErrorCount)
		default:
			if ctx.config.IsDebug {
				log.Printf("jetrules: MAX LOOP REACHED, maxLooping is %d", rs.MaxLooping)
			}
		}
	}
	for _, hasException := range rs.Exceptions {
		// report jetrules exception, save rete session
		ctx.countError()
		switch {
		case ctx.errorCount <= ctx.config.MaxErrorCount:
			log.Printf("jetrule: jets:exception caught: %s", hasException)
			if ctx.errorOutputCh != nil {
				peRow := ctx.newProcessError()
				peRow.ErrorMessage = fmt.Sprintf("jets:exception caught: %s", hasException)
				if ctx.config.MaxReteSessionsSaved > 0 && ctx.nbrReteSessionsSaved < ctx.config.MaxReteSessionsSaved {
					ctx.nbrReteSessionsSaved++
					peRow.ReteSessionSaved = "Y"
					peRow.ReteSessionTriples = sql.NullString{String: rdfSession.EncodeRdfSession(), Valid: true}
				}
				peRow.write2Chan(ctx.errorOutputCh, ctx.done)
			}
		case ctx.errorCount == ctx.config.MaxErrorCount+1:
			log.Printf("jetrules: reached max_error_count (%d), stop reporting errors", ctx.config.MaxErrorCount)
		default:
			if ctx.config.IsDebug {
				log.Printf("jetrule: jets:exception caught: %s", hasException)
			}
		}
	}
}

// RuleSetsConfig is what RunRuleSets reads besides the sessions. A pipeline
// builds it from its JetrulesSpec; the rules unit-test harness from the
// jetrules_config of a test.
type RuleSetsConfig struct {
	// MaxLooping, when not 0, replaces every rule set's $max_looping
	// (JetrulesSpec.MaxLooping).
	MaxLooping int
	IsDebug    bool
	// AfterRuleSet, when not nil, is called once for each rule set that ran,
	// after its loop and its exception scan and before its rete session is
	// released, with that rule set's outcome. executeRules reports failures
	// through it; it must not retain rdfSession.
	AfterRuleSet func(rdfSession JetRdfSession, outcome *RuleSetOutcome)
	// Timing, when not nil, receives the time of each phase of the loop, read on
	// the monotonic clock. It is nil in every pipeline, and RunRuleSets then reads
	// no clock at all. The rules_bench command (jets/cmds/rules_bench) sets it.
	Timing RuleSetsTimer
}

// RuleSetsTimer receives RunRuleSets' phase times. Its methods are called on the
// goroutine running RunRuleSets, between the phases they time, so an
// implementation that is slow delays the loop and is counted in no phase of
// RuleSetTiming. The caller's own measure around RunRuleSets does include it.
type RuleSetsTimer interface {
	// InputAsserted is called once, after assertInput returned, with its time.
	InputAsserted(d time.Duration)
	// RuleSetDone is called once per rule set that ran, after its exception scan
	// and before its rete session is released, so that the timer may read the
	// sessions. It must not retain reteSession or rdfSession.
	RuleSetDone(rdfSession JetRdfSession, reteSession JetReteSession, timing *RuleSetTiming)
	// RuleSetReleased is called after each RuleSetDone, once the rule set's rete
	// session is released, with the same timing and its Release set. A rule set
	// that ends on an error releases its rete session without either call.
	RuleSetReleased(timing *RuleSetTiming)
}

// RuleSetTiming is the time one rule set took in RunRuleSets, by phase. Every
// duration is wall time on the monotonic clock. The input assertion, which runs
// inside the first rule set, is not in any of them: it is
// RuleSetsTimer.InputAsserted.
type RuleSetTiming struct {
	RuleSet string
	// ReteSession is NewReteSession: the rete session's set-up for this rule set.
	ReteSession time.Duration
	// Prepare is the erase of jets:loop and jets:completed and the read of
	// $max_looping.
	Prepare time.Duration
	// Loops holds one ExecuteRules time per loop run, loop 0 first.
	Loops []time.Duration
	// Control is the looping protocol around ExecuteRules, summed over the loops:
	// the jets:loop inserts and the jets:completed checks.
	Control time.Duration
	// ExceptionScan is the scan of (jets:iState jets:exception ?) at the end.
	ExceptionScan time.Duration
	// Total runs from before NewReteSession to after the exception scan, less the
	// input assertion.
	Total time.Duration
	// Release is the rete session's Release() at the end of the rule set. It is
	// not in Total: it runs after RuleSetDone, and is read by RuleSetReleased.
	Release time.Duration
}

// RuleSetOutcome is what happened in one rule set.
type RuleSetOutcome struct {
	RuleSet string
	// MaxLooping is the maximum in force, from the rule file's $max_looping or
	// RuleSetsConfig.MaxLooping; 0 means the rule set does not loop and runs
	// loop 0 only.
	MaxLooping int
	// Loops is the last loop value run: 0 is the pre-loop pass, and looping
	// starts at 1.
	Loops int
	// Completed is true when the rule set asserted (jets:iState jets:completed ?).
	Completed bool
	// MaxLoopReached is true when the loop ran out of iterations: every loop
	// MaxLooping allows ran, and none set jets:completed or returned an
	// ExecuteRules error. Completion or an error on the last allowed loop is not
	// the maximum reached.
	MaxLoopReached bool
	// ExecuteErr is the error ExecuteRules returned, which ends the rule set's
	// loop; the max vertex visit limit is one.
	ExecuteErr error
	// Exceptions are the objects of (jets:iState jets:exception ?) that this
	// rule set raised: in the rdf session once it has run, and not there when it
	// started. An exception stays in the session for the later rule sets, whose
	// rules may read it, but only the rule set that raised it reports it
	// (decided 2026-10-11: report each exception
	// once). See exceptionKey for what makes two exceptions the same.
	Exceptions []string
}

// RuleSetsOutcome is what happened when RunRuleSets ran a process's rule sets
// over one rdf session.
type RuleSetsOutcome struct {
	// RuleSets holds one outcome per rule set that ran, in order.
	RuleSets []RuleSetOutcome
	// Completed is true when every rule set that loops asserted jets:completed,
	// none returned an ExecuteRules error, and Err is nil.
	Completed bool
	// Loops is the last loop value run by the last rule set that ran.
	Loops int
	// MaxLoopReached is true when any rule set reached its maximum.
	MaxLoopReached bool
	// ExecuteErr is the first ExecuteRules error of any rule set.
	ExecuteErr error
	// Exceptions are every rule set's Exceptions, in order, as pipelines report
	// them: each exception once, from the rule set that raised it.
	Exceptions []string
	// Err is set when the rule sets could not be run to the end: no rule set for
	// the process, a rete session that could not be created, the input that could
	// not be asserted, or an unreadable $max_looping. RuleSets then holds the rule
	// sets that ran before it.
	Err error
}

// Failed reports whether the bundle failed rule execution in on_error's sense:
// an ExecuteRules error, the maximum loop count reached, or a jets:exception.
func (o *RuleSetsOutcome) Failed() bool {
	return o.ExecuteErr != nil || o.MaxLoopReached || len(o.Exceptions) > 0
}

// RunRuleSets runs the rule sets of engine's process over rdfSession: the rule
// loop of a jetrules pipeline, shared with the rules unit-test harness so that a
// test and a pipeline run one loop. It touches no channel.
//
// The rule sets are the workspace control's for engine.MainRuleFile(): a rule
// sequence's, or the one rule set of that name. For each one it creates a rete
// session and runs the looping protocol: erase (jets:iState jets:loop ?) and
// (jets:iState jets:completed ?), then for each loop from 0 to the maximum
// insert (jets:iState jets:loop n) from 1, call ExecuteRules, and stop on an
// ExecuteRules error or on jets:completed; then scan for jets:exception and keep
// the exceptions that were not in the session when the rule set started.
//
// assertInput asserts the input into rdfSession. It is called once, after the
// first rule set's rete session is created and before any rule set runs, which
// is the order executeRules has always used.
//
// **Precondition: call engine.JetResources() before opening rdfSession.** Both
// adaptors create the JetResources on first use, through the meta graph's
// resource manager, and the meta graph locks when the first rdf session opens:
// after that a new meta resource is refused, a nil node on Go and an error on
// C++. (On C++ it aborted the process until 2026-10-11.) A pipeline meets it
// because
// AssertSourcePeriodInfo, at pipe construction, and executeRules both call it
// first; the harness must call it before NewRdfSession. RunRuleSets cannot do it
// for the caller, since the session is already open when it is called. The
// same holds for AssertTextRow, which reads the session's JetResources.
func RunRuleSets(rdfSession JetRdfSession, engine JetRuleEngine, config *RuleSetsConfig,
	assertInput func(rdfSession JetRdfSession) error) (outcome RuleSetsOutcome) {

	jr := engine.JetResources()
	var maxLooping, iloop int
	var wc *rete.WorkspaceControl
	var rm JetResourceManager
	var reteSession JetReteSession
	var inputAsserted bool
	var ruleFileNames []string
	var err error
	// The exceptions in the rdf session when the current rule set started, which
	// are the previous rule set's scan; nothing between two scans asserts one.
	var exceptionsBefore map[string]bool
	isDebug := config.IsDebug
	// The phase times, read only when there is a timer (RuleSetsConfig.Timing).
	timer := config.Timing
	var timing *RuleSetTiming
	var t0, t1 time.Time
	var inputTime time.Duration

	wc, err = GetWorkspaceControl()
	if err != nil {
		outcome.Err = fmt.Errorf("while getting workspace control in executeRules: %v", err)
		return
	}
	// Loop over all rulesets
	if isDebug {
		log.Printf("jetrules: Looping over rulesets %s", engine.MainRuleFile())
	}
	ruleFileNames = wc.RuleFileNames(engine.MainRuleFile())
	if len(ruleFileNames) == 0 {
		outcome.Err = fmt.Errorf("error: no rulesets found for main rule file name %s", engine.MainRuleFile())
		return
	}
	outcome.Completed = true
	defer func() {
		if outcome.Err != nil || outcome.ExecuteErr != nil {
			outcome.Completed = false
		}
	}()
	for _, ruleset := range ruleFileNames {
		if timer != nil {
			timing = &RuleSetTiming{RuleSet: ruleset}
			inputTime = 0
			t0 = time.Now()
		}
		// Create the rete session
		reteSession, err = rdfSession.NewReteSession(ruleset)
		rm = rdfSession.GetResourceManager()
		if timer != nil {
			timing.ReteSession = time.Since(t0)
		}
		if err != nil {
			outcome.Err = fmt.Errorf("error: while creating rete session for ruleset %s: %v", ruleset, err)
			return
		}
		// From here every return releases the rete session, as the end of the
		// rule set does.
		if !inputAsserted {
			// Assert the input records to rdf session
			if timer != nil {
				t1 = time.Now()
			}
			err = assertInput(rdfSession)
			if timer != nil {
				timer.InputAsserted(time.Since(t1))
				// Subtracted from the rule set's Total with the callback's own time,
				// which is in no phase.
				inputTime = time.Since(t1)
			}
			if err != nil {
				outcome.Err = fmt.Errorf("while asserting input records to rdf session: %v", err)
				reteSession.Release()
				return
			}
			inputAsserted = true
		}
		if timer != nil {
			t1 = time.Now()
		}

		// Step 0 of loop is pre loop or no loop
		// Step 1+ for looping
		rdfSession.Erase(jr.Jets__istate, jr.Jets__loop, nil)
		rdfSession.Erase(jr.Jets__istate, jr.Jets__completed, nil)
		maxLooping = 0
		if config.MaxLooping == 0 {
			// get the $max_looping of the workspace
			v, err := GetRuleEngineConfig(ruleset, "$max_looping")
			if err != nil {
				outcome.Err = fmt.Errorf(
					"error: while getting '$max_looping' property from workspace %s: %v",
					ruleset, err)
				reteSession.Release()
				return
			}
			if len(v) > 0 {
				maxLooping, err = strconv.Atoi(v)
				if err != nil {
					outcome.Err = fmt.Errorf(
						"error: invalid '$max_looping' property in workspace %s: %v",
						ruleset, err)
					reteSession.Release()
					return
				}
			}
		} else {
			maxLooping = config.MaxLooping
		}
		if maxLooping > 0 {
			log.Printf("jetrules: looping in use, max number of loops is %d", maxLooping)
		}
		rs := RuleSetOutcome{RuleSet: ruleset, MaxLooping: maxLooping}
		if timer != nil {
			timing.Prepare = time.Since(t1)
		}
		// do for iloop <= maxloop (since looping start at one!)
		for iloop = 0; iloop <= maxLooping; iloop++ {
			rs.Loops = iloop
			if timer != nil {
				t1 = time.Now()
			}
			if iloop > 0 {
				rdfSession.Insert(jr.Jets__istate, jr.Jets__loop, rm.NewIntLiteral(iloop))
			}
			if timer != nil {
				now := time.Now()
				timing.Control += now.Sub(t1)
				t1 = now
			}
			err2 := reteSession.ExecuteRules()
			if timer != nil {
				now := time.Now()
				timing.Loops = append(timing.Loops, now.Sub(t1))
				t1 = now
			}
			if err2 != nil {
				rs.ExecuteErr = err2
				break
			}
			// Check if looping is completed (Jets__completed)
			completed := rdfSession.ContainsSP(jr.Jets__istate, jr.Jets__completed)
			if timer != nil {
				timing.Control += time.Since(t1)
			}
			if completed {
				log.Printf("jetrules: Rete Session Looping Completed with iloop %d", iloop)
				rs.Completed = true
				break
			}
		}
		// The loop ran out only when it went past the last allowed iteration;
		// a break on completion or on an error leaves iloop at that iteration.
		if maxLooping > 0 && iloop > maxLooping {
			// Looped til the end, something might be wrong
			rs.MaxLoopReached = true
		}
		// Check for any jets:exceptions in the rdfSession, and keep the ones this
		// rule set raised. The exceptions stay in the session: a later rule set's
		// rules may read them, and its scan finds them again without reporting them.
		if timer != nil {
			t1 = time.Now()
		}
		exceptionsNow := make(map[string]bool)
		ctor := rdfSession.FindSP(jr.Jets__istate, jr.Jets__exception)
		for !ctor.IsEnd() {
			hasException := ctor.GetObject()
			if hasException != nil {
				key := exceptionKey(hasException)
				exceptionsNow[key] = true
				if !exceptionsBefore[key] {
					rs.Exceptions = append(rs.Exceptions, hasException.String())
				}
			}
			ctor.Next()
		}
		ctor.Release()
		exceptionsBefore = exceptionsNow
		if timer != nil {
			timing.ExceptionScan = time.Since(t1)
			timing.Total = time.Since(t0) - inputTime
		}

		outcome.RuleSets = append(outcome.RuleSets, rs)
		outcome.Loops = rs.Loops
		if maxLooping > 0 && !rs.Completed {
			outcome.Completed = false
		}
		outcome.MaxLoopReached = outcome.MaxLoopReached || rs.MaxLoopReached
		if outcome.ExecuteErr == nil {
			outcome.ExecuteErr = rs.ExecuteErr
		}
		outcome.Exceptions = append(outcome.Exceptions, rs.Exceptions...)
		if config.AfterRuleSet != nil {
			config.AfterRuleSet(rdfSession, &outcome.RuleSets[len(outcome.RuleSets)-1])
		}
		if timer != nil {
			timer.RuleSetDone(rdfSession, reteSession, timing)
			t1 = time.Now()
		}
		reteSession.Release()
		if timer != nil {
			timing.Release = time.Since(t1)
			timer.RuleSetReleased(timing)
		}
	}
	return
}

// exceptionKey identifies the object of a (jets:iState jets:exception ?) triple
// across the scans of a rule sequence: its rdf type and its text.
//
// The triple is the identity that matters, and with its subject and predicate
// fixed it is the object node; the rdf session is a set of triples, so one
// exception value is one triple however many rules or rule sets assert it. The
// node itself cannot be the key, because neither adaptor exposes it: Hdle()
// returns the RdfNode wrapper, which GetObject allocates afresh on every call.
// The type and the text name the node instead,
// the type keeping the text "1" apart from the int 1 and a resource from a
// literal of the same name.
//
// Two raises of one value by two rule sets are therefore one exception, reported
// by the first; a value that a later rule set retracted and another raised again
// is absent from the scan between them and is reported again.
func exceptionKey(n RdfNode) string {
	return n.Type() + "\x00" + n.String()
}

func keepObjectForCurrentSourcePeriod(rdfSession JetRdfSession, subject RdfNode) (bool, error) {
	// Check if subject is an entity for the current source period
	// i.e. is not an historical entity comming from the lookback period
	// We don't extract historical entities but only one from the current source period
	// identified with jets:source_period_sequence == 0 or
	// entities created during the rule session, identified with jets:source_period_sequence is null.
	// Additional Measure: entities with jets:source_period_sequence == 0, must have jets:InputRecord
	// as rdf:type to ensure it's a mapped entity and not an injected entity.
	// Note: Do not save the jets:InputRecord marker type on the extracted obj.
	var sourcePeriod int
	var err error
	keepObj := true
	jr := rdfSession.JetResources()
	obj := rdfSession.GetObject(subject, jr.Jets__source_period_sequence)
	if obj != nil && obj.Value() != nil {
		switch v := GetRdfNodeValue(obj).(type) {
		case int:
			sourcePeriod = v
		case string:
			sourcePeriod, err = strconv.Atoi(v)
			if err != nil {
				// invalid source period sequence value, don't extract the obj
				log.Printf("warning: invalid jets:source_period_sequence value for subject %s, expected int, got string: %s, skipping obj extraction",
					subject, v)
				keepObj = false
				sourcePeriod = -1
			}
		default:
			// invalid source period sequence value, don't extract the obj
			log.Printf("warning: invalid jets:source_period_sequence value for subject %s, expected int, got %v (%T), skipping obj extraction",
				subject, GetRdfNodeValue(obj), GetRdfNodeValue(obj))
			keepObj = false
			sourcePeriod = -1
		}
		if sourcePeriod == 0 {
			// Check if obj has marker type jets:InputRecord, extract obj if it does.
			if !rdfSession.Contains(subject, jr.Rdf__type, jr.Jets__input_record) {
				// jets:InputRecord marker is missing, don't extract the obj
				keepObj = false
			}
		} else {
			keepObj = false
		}
	}
	// log.Printf("*** keepObject? subject: %s, sourcePeriod: %d, keepObj: %v", subject, sourcePeriod, keepObj)
	return keepObj, err
}

// NodeKeyer is implemented by an engine's RdfNode when the node has an identity
// key: a comparable value, equal for two nodes exactly when Equals says they are
// the same node, which FindSP and Contains match on. Both adaptors implement it,
// by the engine's own handle, at no cost. A node without one is read as before.
type NodeKeyer interface {
	NodeKey() any
}

// nodeKey is n's identity key, or nil when it has none.
func nodeKey(n RdfNode) any {
	if k, ok := n.(NodeKeyer); ok {
		return k.NodeKey()
	}
	return nil
}

// PredicateKeyer is implemented by an engine's TripleIterator when it can give
// the current triple's predicate's identity key, NodeKey of GetPredicate, without
// making the node. Both adaptors implement it.
type PredicateKeyer interface {
	PredicateKey() any
}

// columnReader reads the columns of an output channel that come from the graph,
// for one subject at a time, in one pass over the subject's triples grouped by
// predicate, rather than with one FindSP per column.
//
// Each column's predicate is the node FindSP read, rm.NewResource(column), looked
// up once per session rather than once per subject, and a triple is put in the
// column whose predicate is the same node, by identity key: so a column's objects
// are FindSP's. And they come in FindSP's order, which a multi-valued column
// keeps: on the C++ engine, as on the retired Go one, FindS and FindSP walk the
// same graphs in the same order and, within a graph, the same container of a
// (subject, predicate)'s objects.
//
// When a predicate has no identity key, the reader falls back to one FindSP per
// column, which is the extraction as it was.
type columnReader struct {
	// names are each slot's predicate name; a duplicated column shares a slot
	names []string
	// colSlot is each column's slot, or -1 for a column not read from the graph:
	// a special encoding, rdf:type or jets:source_period_sequence
	colSlot []int
	// preds are each slot's predicate in the session bound
	preds []RdfNode
	// slotOf maps a predicate's identity key to its slot; nil reads by FindSP
	slotOf map[any]int
	// objects are each slot's objects for the current subject, reused across subjects
	objects [][]RdfNode
}

func newColumnReader(columns []string, outChannel *JetrulesOutputChan) *columnReader {
	r := &columnReader{colSlot: make([]int, len(columns))}
	slot := make(map[string]int, len(columns))
	for i, p := range columns {
		if outChannel.JrColumnEncodings[p] != nil || p == "rdf:type" || p == "jets:source_period_sequence" {
			r.colSlot[i] = -1
			continue
		}
		s, ok := slot[p]
		if !ok {
			s = len(r.names)
			slot[p] = s
			r.names = append(r.names, p)
		}
		r.colSlot[i] = s
	}
	r.objects = make([][]RdfNode, len(r.names))
	r.preds = make([]RdfNode, len(r.names))
	return r
}

// bind looks up the slots' predicates in rdfSession, and reads by FindSP unless
// every one has an identity key.
func (r *columnReader) bind(rdfSession JetRdfSession) {
	rm := rdfSession.GetResourceManager()
	r.slotOf = make(map[any]int, len(r.names))
	for s, name := range r.names {
		r.preds[s] = rm.NewResource(name)
		k := nodeKey(r.preds[s])
		if k == nil {
			r.slotOf = nil
			continue
		}
		if r.slotOf != nil {
			r.slotOf[k] = s
		}
	}
}

// read collects subject's objects for every graph column.
func (r *columnReader) read(rdfSession JetRdfSession, subject RdfNode) {
	for i := range r.objects {
		clear(r.objects[i])
		r.objects[i] = r.objects[i][:0]
	}
	if len(r.objects) == 0 {
		return
	}
	// A Find returns nil when the engine refuses its arguments; the column is then
	// empty.
	if r.slotOf == nil {
		for s, p := range r.preds {
			itor := rdfSession.FindSP(subject, p)
			if itor == nil {
				continue
			}
			for !itor.IsEnd() {
				r.objects[s] = append(r.objects[s], itor.GetObject())
				itor.Next()
			}
			itor.Release()
		}
		return
	}
	itor := rdfSession.FindS(subject)
	if itor == nil {
		return
	}
	pk, _ := itor.(PredicateKeyer)
	for !itor.IsEnd() {
		var key any
		if pk != nil {
			key = pk.PredicateKey()
		} else {
			key = nodeKey(itor.GetPredicate())
		}
		if s, ok := r.slotOf[key]; ok {
			r.objects[s] = append(r.objects[s], itor.GetObject())
		}
		itor.Next()
	}
	itor.Release()
}

// column is column i's objects for the subject last read, nil for a column not
// read from the graph.
func (r *columnReader) column(i int) []RdfNode {
	if s := r.colSlot[i]; s >= 0 {
		return r.objects[s]
	}
	return nil
}

// entityRow is subject's row of columns, before the channel's column evaluators.
func (ctx *JrPoolWorker) entityRow(rdfSession JetRdfSession, subject RdfNode, columns []string,
	cols *columnReader, currentSourcePeriod int, outChannel *JetrulesOutputChan) []any {
	entityRow := make([]any, len(columns))
	cols.read(rdfSession, subject)
	for i, p := range columns {
		specialEncoding := outChannel.JrColumnEncodings[p]
		if specialEncoding != nil {
			// Special encoding for this column, extract the entire object as a json/toon/map[string]any
			entityRow[i] = specialEncoding.encodeColumnData(rdfSession, subject, ctx.rejectedFilter(rdfSession))
		} else {
			entityRow[i] = ctx.extractLiteralValue(rdfSession, subject, p, cols.column(i), currentSourcePeriod, outChannel)
		}
	}
	return entityRow
}

// extractLiteralValue is column pname's value for subject: objects are the
// column's objects, as columnReader gives them.
func (ctx *JrPoolWorker) extractLiteralValue(rdfSession JetRdfSession, subject RdfNode, pname string,
	objects []RdfNode, currentSourcePeriod int, outChannel *JetrulesOutputChan) any {
	var data any
	var dataArr []any
	var isArray bool
	switch pname {
	case "jets:source_period_sequence":
		// Set the current source period to the extracted data based on the value in the rdf session
		data = currentSourcePeriod
	case "rdf:type":
		// Special handling for rdf:type, keep only the asserted rdf:type, which is the channel's class name
		data = []any{outChannel.ClassName}
	default:
		data = nil
		isArray = false
		for _, o := range objects {
			value := GetRdfNodeValue(o)
			if data == nil {
				data = value
			} else {
				if isArray {
					dataArr = append(dataArr, value)
				} else {
					dataArr = []any{data, value}
					isArray = true
				}
			}
		}
		if isArray {
			// The graph returns a subject's values in its hash set's order, which
			// is seeded per process; sorting makes the cell a function of its
			// values alone. A single value is left as it is.
			sortCellValues(dataArr)
		}
		if ctx.multiValueDataProperties[pname] {
			if isArray {
				data = dataArr
			} else {
				data = []any{data}
			}
		} else {
			if isArray {
				// A text property keeps its values as an array, which is written as an
				// array literal; any other type is set to null. Both are reported, and
				// count toward max_error_count (a text property was reported by nothing
				// until 2026-10-13).
				if ctx.column2RdfType[pname] == "text" {
					data = dataArr
					ctx.reportMultipleValues(rdfSession, subject, pname,
						fmt.Sprintf("property %s is not multi-value but has %d text values for subject %s, keeping all of them as an array",
							pname, len(dataArr), subject))
				} else {
					data = nil
					ctx.reportMultipleValues(rdfSession, subject, pname,
						fmt.Sprintf("property %s is not multi-value but has multiple values for subject %s, setting value to null",
							pname, subject))
				}
			}
		}
	}
	return data
}

// sortCellValues puts a multi-valued cell's values in a total order that
// depends on the values only, not on the order the graph returned them in:
// numbers numerically, dates and datetimes chronologically, text bytewise. Values
// of different kinds are grouped by kind, in the order of cellValueRank. It is
// the counterpart, for literal columns, of sortEntityLists for an encoded
// entity; that one orders on a rendering, which would put 10 before 9.
func sortCellValues(values []any) {
	if len(values) < 2 {
		return
	}
	slices.SortStableFunc(values, compareCellValues)
}

// cellValueRank is the order of the kinds GetRdfNodeValue returns: null, then
// numbers, then dates and datetimes, then text, then anything else.
func cellValueRank(v any) int {
	switch v.(type) {
	case nil:
		return 0
	case int, uint, float64:
		return 1
	case time.Time:
		return 2
	case string:
		return 3
	default:
		return 4
	}
}

// compareCellValues is a total order on cell values. Two values it reports
// equal have the same type and the same rendering, so no output can tell which
// came first and the sort's result does not depend on its input order.
func compareCellValues(a, b any) int {
	ra, rb := cellValueRank(a), cellValueRank(b)
	if ra != rb {
		return cmp.Compare(ra, rb)
	}
	switch ra {
	case 0:
		return 0
	case 1:
		if c := compareNumbers(a, b); c != 0 {
			return c
		}
		// Equal numbers of different types, int 1 and double 1: by type; and
		// -0 before 0, which render differently.
		if c := cmp.Compare(numberTypeRank(a), numberTypeRank(b)); c != 0 {
			return c
		}
		if fa, ok := a.(float64); ok {
			return -cmp.Compare(boolRank(math.Signbit(fa)), boolRank(math.Signbit(b.(float64))))
		}
		return 0
	case 2:
		ta, tb := a.(time.Time), b.(time.Time)
		if c := ta.Compare(tb); c != 0 {
			return c
		}
		// One instant in two zones renders differently.
		return strings.Compare(ta.Format(time.RFC3339Nano), tb.Format(time.RFC3339Nano))
	case 3:
		return strings.Compare(a.(string), b.(string))
	default:
		if c := strings.Compare(fmt.Sprintf("%T", a), fmt.Sprintf("%T", b)); c != 0 {
			return c
		}
		return strings.Compare(fmt.Sprintf("%v", a), fmt.Sprintf("%v", b))
	}
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

func numberTypeRank(v any) int {
	switch v.(type) {
	case int:
		return 0
	case uint:
		return 1
	default:
		return 2
	}
}

// compareNumbers compares two of int, uint and float64 by value, exactly: a
// conversion to float64 would make distinct large integers equal, and an order
// that is not transitive is not a total one. NaN is after every other number.
func compareNumbers(a, b any) int {
	switch x := a.(type) {
	case int:
		if y, ok := b.(int); ok {
			return cmp.Compare(x, y)
		}
	case uint:
		if y, ok := b.(uint); ok {
			return cmp.Compare(x, y)
		}
	case float64:
		if y, ok := b.(float64); ok && !math.IsNaN(x) && !math.IsNaN(y) {
			return cmp.Compare(x, y)
		}
	}
	na, nb := isNaN(a), isNaN(b)
	switch {
	case na && nb:
		return 0
	case na:
		return 1
	case nb:
		return -1
	}
	return bigFloat(a).Cmp(bigFloat(b))
}

func isNaN(v any) bool {
	f, ok := v.(float64)
	return ok && math.IsNaN(f)
}

func bigFloat(v any) *big.Float {
	switch x := v.(type) {
	case int:
		return new(big.Float).SetInt64(int64(x))
	case uint:
		return new(big.Float).SetUint64(uint64(x))
	default:
		return new(big.Float).SetFloat64(v.(float64))
	}
}

// reportMultipleValues reports a property that is not multi-value and has
// several values on subject: to the log, and to the error channel up to
// max_error_count, with the subject's key in row_jets_key and the property in
// input_column.
func (ctx *JrPoolWorker) reportMultipleValues(rdfSession JetRdfSession, subject RdfNode, pname, msg string) {
	ctx.countError()
	switch {
	case ctx.errorCount <= ctx.config.MaxErrorCount:
		log.Printf("warning: %s", msg)
		if ctx.errorOutputCh != nil {
			peRow := ctx.newProcessError()
			peRow.RowJetsKey = sql.NullString{String: subjectJetsKey(rdfSession, subject), Valid: true}
			peRow.InputColumn = sql.NullString{String: pname, Valid: true}
			peRow.ErrorMessage = msg
			peRow.write2Chan(ctx.errorOutputCh, ctx.done)
		}
	case ctx.errorCount == ctx.config.MaxErrorCount+1:
		log.Printf("jetrules: reached max_error_count (%d), stop reporting errors", ctx.config.MaxErrorCount)
	default:
		if ctx.config.IsDebug {
			log.Printf("warning: %s", msg)
		}
	}
}

func (ctx *JrPoolWorker) extractSessionData(rdfSession JetRdfSession,
	outChannel *JetrulesOutputChan, config *ChannelSpec) error {

	jr := rdfSession.JetResources()
	rm := rdfSession.GetResourceManager()
	entityCount := 0
	columns := config.Columns
	cols := newColumnReader(columns, outChannel)
	cols.bind(rdfSession)
	var keepObj bool
	var err error
	isDebug := ctx.config.IsDebug
	currentSourcePeriod := ctx.config.CurrentSourcePeriod

	// Extract entity by rdf type
	if isDebug {
		log.Printf("*** Pool Worker == Extracting entities of class %s", outChannel.ClassName)
	}
	ctor := rdfSession.FindSPO(nil, jr.Rdf__type, rm.NewResource(outChannel.ClassName))
	for !ctor.IsEnd() {
		subject := ctor.GetSubject()
		keepObj, err = keepObjectForCurrentSourcePeriod(rdfSession, subject)
		if err != nil {
			log.Printf("error: failed to determine if object should be kept for subject %s: %v", subject, err)
			ctor.Next()
			continue
		}
		// extract entity if we keep it (i.e. not an historical entity) and no rule
		// rejected it
		if keepObj && !ctx.isRejected(rdfSession, subject) {
			// log.Printf("*** Extracting entity for subject %s", subject)
			entityRow := ctx.entityRow(rdfSession, subject, columns, cols, currentSourcePeriod, outChannel)
			// Apply the TransformationColumn, these are const values
			// NOTE there is no initialize and done called on the column evaluators
			//      since they should be only of type 'select' or 'value'
			// Note: using entityRow as both current value and input for the purpose of these operators
			for i := range outChannel.ColumnEvaluators {
				err := outChannel.ColumnEvaluators[i].Update(&entityRow, &entityRow)
				if err != nil {
					err = fmt.Errorf("while calling column transformation from jetrules extract session data: %v", err)
					log.Println(err)
					return err
				}
			}
			// Send the record to output channel
			// log.Printf("*** Extracted ENTITY_ROW: %v", entityRow)
			select {
			case outChannel.OutputCh.Channel <- entityRow:
				entityCount += 1
			case <-ctx.done:
				log.Printf("jetrule extractSessionData writing to '%s' interrupted", outChannel.OutputCh.Name)
				return nil
			}
		}
		ctor.Next()
	}
	ctor.Release()
	// log.Printf("*** jetrules: Extracted %d entities for class %s", entityCount, outChannel.ClassName)
	if isDebug {
		log.Printf("jetrules: Extracted %d entities for class %s", entityCount, outChannel.ClassName)
	}
	return nil
}

func assertInputRecords(config *JetrulesSpec, source *InputChannel, rdfType2Columns map[string][]string,
	rdfSession JetRdfSession, inputRecords *[]any) (err error) {

	nrows := 0
	if source.HasGroupedRows {
		// log.Printf("*** Pool Worker == Asserting bundle of %d entities\n", len(*inputRecords))
		for i := range *inputRecords {
			row, ok := (*inputRecords)[i].([]any)
			if !ok {
				return fmt.Errorf("error: inputRecords are invalid")
			}
			err = assertInputRow(config, rdfSession, &row, rdfType2Columns)
			if err != nil {
				return fmt.Errorf("while asserting input record %d: %v", i, err)
			}
			nrows += 1
		}
	} else {
		// log.Printf("*** Pool Worker == Asserting single entities\n")
		err = assertInputRow(config, rdfSession, inputRecords, rdfType2Columns)
		if err != nil {
			return fmt.Errorf("while asserting input records: %v", err)
		}
		nrows += 1
	}
	if config.IsDebug {
		log.Printf("jetrules: Asserted %d input records", nrows)
	}
	return
}

func assertInputRow(config *JetrulesSpec, rdfSession JetRdfSession, row *[]any, rdfType2Columns map[string][]string) (err error) {
	var predicate RdfNode
	// assert record i
	var jetsKey string
	var rdfTypes []any
	var sourcePeriodSequence int
	var subject RdfNode
	var node RdfNode
	jr := rdfSession.JetResources()
	rm := rdfSession.GetResourceManager()

	// Input channel have a class name, which will have jets:key, rdf:type, jets:source_period_sequence in pos 0, 1 and 2 resp.
	var ok bool
	jetsKey = inputRowJetsKey(config, *row)

	rdfTypes, ok = (*row)[1].([]any)
	if !ok {
		if config.InputRdfType != "" {
			// Use class name from config, and generate jets:key and set source period sequence to -1 (i.e. not from the input data but generated during the rule session)
			rdfTypes = []any{config.InputRdfType}
		} else {
			return fmt.Errorf("error: input rdf:Type not provided and invalid rdf:type in the row")
		}
	}
	assertType := rdfTypes[0].(string)
	if config.IsDebug {
		log.Printf("Asserting Input Record with rdf:type %s and jets:key %s", assertType, jetsKey)
	}
	columns := rdfType2Columns[assertType]
	if len(columns) == 0 {
		return fmt.Errorf("error: no columns found for rdf:type %s in input record", assertType)
	}
	nbrCol := len(columns)
	if config.IsDebug {
		data, err := utils.ZipSlicesNoNil(columns, *row)
		if err != nil {
			return fmt.Errorf("while zipping input columns and values for debug logging: %v", err)
		}
		outBytes, _ := json.Marshal(data)
		log.Printf("Asserting Input Record (zipped no null): %s", string(outBytes))
	}

	// sourcePeriodSequence is file value, ie. the source period of the entity when extracted.
	// will correct below with config.CurrentSourcePeriod
	sourcePeriodSequence, ok = (*row)[2].(int)
	if !ok {
		sourcePeriodSequence = -1
	}

	subject = rm.NewResource(jetsKey)
	err = rdfSession.Insert(subject, jr.Jets__key, rm.NewTextLiteral(jetsKey))
	if err != nil {
		return
	}
	for _, t := range rdfTypes {
		err = rdfSession.Insert(subject, jr.Rdf__type, rm.NewResource(t.(string)))
		if err != nil {
			return
		}
	}

	// jets:source_period_sequence
	// Assert the jets:InputRecord rdf:type if sourcePeriodSequence == -1
	if sourcePeriodSequence == -1 {
		err = rdfSession.Insert(subject, jr.Rdf__type, jr.Jets__input_record)
		if err != nil {
			return
		}
		sourcePeriodSequence = config.CurrentSourcePeriod
	}
	// Insert the jets:source_period_sequence property
	err = rdfSession.Insert(subject, jr.Jets__source_period_sequence,
		rm.NewIntLiteral(config.CurrentSourcePeriod-sourcePeriodSequence))
	if err != nil {
		return
	}

	// assert the rest of the properties
nextField:
	for j := range *row {
		if (*row)[j] == nil {
			continue
		}
		if j < nbrCol {
			cname := columns[j]
			if cname == "rdf:type" || cname == "jets:key" || cname == "jets:source_period_sequence" {
				// already asserted these properties, skip to avoid confusion and potential error
				continue nextField
			}
			predicate = rm.NewResource(cname)
		} else {
			predicate = rm.NewResource(fmt.Sprintf("column%d", j))
		}
		switch vv := (*row)[j].(type) {
		case []any:
			for _, value := range vv {
				node, err = NewRdfNode(value, rm)
				if err != nil {
					return fmt.Errorf("while NewRdfNode for value in array: %v", err)
				}
				err = rdfSession.Insert(subject, predicate, node)
				if err != nil {
					return
				}
			}
		default:
			node, err = NewRdfNode(vv, rm)
			if err != nil {
				return fmt.Errorf("while NewRdfNode: %v", err)
			}
			err = rdfSession.Insert(subject, predicate, node)
			if err != nil {
				return
			}
		}
	}
	return
}

// AssertTextRow asserts one entity into rdfSession from a row of text cells,
// as a CSV export of an entity table holds it: columns names each cell's
// property, in any order, and each cell is cast by that property's type and
// array flag in the workspace's build/properties.json (GetWorkspaceDataProperties),
// the cast a pipeline applies to text input (castToRdfTypeFromTxt). The entity is
// then asserted exactly as a pipeline asserts an input row (assertInputRow).
//
// The three columns assertInputRow reads by position are found by name:
//   - jets:key is optional; absent or blank, the key is a hash of the row;
//   - rdf:type is cast as an array, so `hc:Eligibility` and `{"a","b"}` both
//     work; absent or blank, config.InputRdfType is the type;
//   - jets:source_period_sequence is optional and is usually absent from an
//     export; absent or blank, the entity is of config.CurrentSourcePeriod and
//     is marked jets:InputRecord, as a pipeline's input is.
//
// A blank cell asserts nothing. A column that is not a data property of the
// workspace is an error naming it, and so is a cell that does not cast. The
// rules unit-test harness calls this once per CSV row, through the assertInput
// argument of RunRuleSets; RunRuleSets' precondition on JetResources applies.
//
// The data properties are read through GetWorkspaceDataProperties, which loads
// them once per process and returns the cached map after that, so calling it
// per row costs a lock and a lookup.
func AssertTextRow(config *JetrulesSpec, rdfSession JetRdfSession, columns []string, cells []string) error {
	row, err := CastTextRow(config, columns, cells)
	if err != nil {
		return err
	}
	return AssertCastRow(config, rdfSession, row)
}

// CastRow is a row of text cells cast by CastTextRow and ready for
// AssertCastRow: the layout assertInputRow reads and the typed values.
type CastRow struct {
	assertType string
	layout     []string
	row        []any
}

// CastTextRow is the first half of AssertTextRow: it checks and casts a row of
// text cells, and asserts nothing. A pipeline casts its input when it reads it,
// before the jetrules step, so the rules_bench command casts its input once
// with this and times AssertCastRow alone. A CastRow may be asserted any number
// of times, into any session.
func CastTextRow(config *JetrulesSpec, columns []string, cells []string) (*CastRow, error) {
	if len(cells) != len(columns) {
		return nil, fmt.Errorf("error: row has %d cells for %d columns", len(cells), len(columns))
	}
	dpMap, err := GetWorkspaceDataProperties()
	if err != nil {
		return nil, err
	}
	// assertInputRow's layout: jets:key, rdf:type, jets:source_period_sequence,
	// then the other columns in the order given.
	layout := make([]string, 3, len(columns)+3)
	layout[0], layout[1], layout[2] = "jets:key", "rdf:type", "jets:source_period_sequence"
	row := make([]any, 3, len(columns)+3)
	for i, column := range columns {
		dp := dpMap[column]
		if dp == nil {
			return nil, fmt.Errorf("error: column '%s' is not a data property of the workspace", column)
		}
		isArray := dp.AsArray
		if column == "rdf:type" {
			isArray = true
		}
		value, err := castToRdfTypeFromTxt(cells[i], dp.Type, &isArray)
		if err != nil {
			return nil, fmt.Errorf("error: column '%s' value '%s' is not a %s: %v", column, cells[i], dp.Type, err)
		}
		switch column {
		case "jets:key":
			row[0] = value
		case "rdf:type":
			row[1] = value
		case "jets:source_period_sequence":
			row[2] = value
		default:
			layout = append(layout, column)
			row = append(row, value)
		}
	}
	// assertInputRow looks the columns up by the entity's first rdf:type.
	assertType := config.InputRdfType
	if types, ok := row[1].([]any); ok && len(types) > 0 {
		if assertType, ok = types[0].(string); !ok {
			return nil, fmt.Errorf("error: rdf:type value %v (%T) is not a resource name", types[0], types[0])
		}
	} else {
		row[1] = nil
	}
	return &CastRow{assertType: assertType, layout: layout, row: row}, nil
}

// AssertCastRow is the second half of AssertTextRow: it asserts a row cast by
// CastTextRow into rdfSession, exactly as a pipeline asserts an input row
// (assertInputRow). It leaves the CastRow unchanged.
func AssertCastRow(config *JetrulesSpec, rdfSession JetRdfSession, cr *CastRow) error {
	row := cr.row
	return assertInputRow(config, rdfSession, &row, map[string][]string{cr.assertType: cr.layout})
}

// NewRdfNode returns the error of a node the engine did not create (NodeErr).
func NewRdfNode(inValue any, re JetResourceManager) (RdfNode, error) {
	node, err := newRdfNode(inValue, re)
	if err != nil {
		return nil, err
	}
	if err = NodeErr(node); err != nil {
		return nil, err
	}
	return node, nil
}

func newRdfNode(inValue any, re JetResourceManager) (RdfNode, error) {
	switch vv := inValue.(type) {
	case string:
		return re.NewTextLiteral(vv), nil
	case int:
		return re.NewIntLiteral(vv), nil
	case uint:
		return re.NewUIntLiteral(vv), nil
	case float64:
		return re.NewDoubleLiteral(vv), nil
	case time.Time:
		// Check if it's a date or a datetime
		if vv.Hour() == 0 && vv.Minute() == 0 && vv.Second() == 0 {
			// Date
			return re.NewDateDetails(vv.Year(), int(vv.Month()), vv.Day()), nil
		} else {
			// Datetime
			return re.NewDatetimeDetails(vv.Year(), int(vv.Month()), vv.Day(),
				vv.Hour(), vv.Minute(), vv.Second()), nil
		}
	case int64:
		return re.NewIntLiteral(int(vv)), nil
	case uint64:
		return re.NewUIntLiteral(uint(vv)), nil
	case int32:
		return re.NewIntLiteral(int(vv)), nil
	case uint32:
		return re.NewUIntLiteral(uint(vv)), nil
	case float32:
		return re.NewDoubleLiteral(float64(vv)), nil
	default:
		return nil, fmt.Errorf("error: unknown type %T for NewRdfNode", vv)
	}
}
