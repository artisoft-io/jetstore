package compute_pipes

import (
	"log"
	"sync"
)

// JrPoolManager manages a pool of JrPoolWorkers for jetrules execution

// JrPoolManager manage a pool of workers to execute rules in parallel
// jrPoolWg is a wait group of the workers.
// The WorkersTaskCh is closed in jetrules operator
type JrPoolManager struct {
	config        *JetrulesSpec
	WorkersTaskCh chan []any
	ErrorOutputCh *OutputChannel
	jrPoolWg      *sync.WaitGroup
	WaitForDone   *sync.WaitGroup
}

// Create the JrPoolManager, it will be set to the receiving BuilderContext
func (ctx *BuilderContext) NewJrPoolManager(
	config *JetrulesSpec, source *InputChannel, rdfType2Columns map[string][]string, ruleEngine JetRuleEngine,
	errorOutputCh *OutputChannel, outputChannels []*JetrulesOutputChan,
	jetrulesWorkerResultCh chan JetrulesWorkerResult, stats *OptimizerStats) (jrpm *JrPoolManager) {

	log.Println("Starting the Pool Manager")
	if config.PoolSize < 1 {
		log.Printf("warning: cannot have a worker pool of size less than 1, setting to 1")
		config.PoolSize = 1
	}

	// Create the pool manager
	jrpm = &JrPoolManager{
		config:        config,
		WorkersTaskCh: make(chan []any, 1),
		ErrorOutputCh: errorOutputCh,
		jrPoolWg:      new(sync.WaitGroup),
		WaitForDone:   new(sync.WaitGroup),
	}
	jrpm.WaitForDone.Add(1)

	// Create a channel for the workers to report results
	workersResultCh := make(chan JetrulesWorkerResult)
	// Collect the results from all the workers.
	//
	// The collector reads every result until the pool closes workersResultCh,
	// keeping the first error. A worker that fails reports to this unbuffered
	// channel before it returns, so the collector must not stop at the first
	// error: until 2026-12-19 it did, and a second worker that failed blocked on
	// its report for ever. The pool then never finished, Finally never returned,
	// the step's output and error channels were never closed, and their table
	// writers held their COPY open until the Lambda timed out. Any bundle that
	// fails every worker receiving it does this, an input row typed with a class
	// that has no columns for one.
	go func() {
		var sessionCount int64
		var errorCount int64
		var err error
		for workerResult := range workersResultCh {
			sessionCount += workerResult.ReteSessionCount
			errorCount += workerResult.ErrorsCount
			if workerResult.Err != nil && err == nil {
				err = workerResult.Err
			}
		}
		if err != nil {
			// Interrupt the whole process, there's been an error while executing
			// rules. A failing worker has closed done already; the node's partial
			// statistics, reported once the workers are done, have not.
			// Avoid closing a closed channel
			select {
			case <-ctx.done:
			default:
				close(ctx.done)
			}
		}
		// Send out the collected result. jetrulesWorkerResultCh is buffered and
		// takes this one result, so the send is tried before done is looked at:
		// done is closed by then when the step failed, and a select between the
		// two would drop the error half the time.
		result := JetrulesWorkerResult{
			ReteSessionCount: sessionCount,
			ErrorsCount:      errorCount,
			Err:              err}
		select {
		case jetrulesWorkerResultCh <- result:
		default:
			select {
			case jetrulesWorkerResultCh <- result:
			case <-ctx.done:
				log.Printf("Collecting results from JrPoolWorkers interrupted")
			}
		}
		close(jetrulesWorkerResultCh)
	}()

	// Set up all the workers, use a wait group to track when they are all done
	// to close workersResultCh
	go func() {
		log.Println("Starting a Worker Pool of size", config.PoolSize)
		for i := 0; i < config.PoolSize; i++ {
			jrpm.jrPoolWg.Add(1)
			go func() {
				defer jrpm.jrPoolWg.Done()
				worker := ctx.NewJrPoolWorker(config, source, rdfType2Columns, ruleEngine,
					jrpm.ErrorOutputCh, outputChannels, ctx.done, ctx.errCh)
				worker.stats = stats
				worker.DoWork(jrpm, workersResultCh)
			}()
		}
		jrpm.jrPoolWg.Wait()
		// The node's partial statistics, once its workers are done, unless the
		// step has already failed.
		if stats != nil {
			select {
			case <-ctx.done:
			default:
				if err := ctx.writeOptimizerStatsPartial(stats); err != nil {
					log.Println(err)
					select {
					case workersResultCh <- JetrulesWorkerResult{Err: err}:
					case <-ctx.done:
					}
				}
			}
		}
		jrpm.WaitForDone.Done()
		close(workersResultCh)
		log.Println("Jetrules Worker Pool Completed")
	}()
	return
}
