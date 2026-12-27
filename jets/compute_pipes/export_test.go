package compute_pipes

import (
	"maps"
	"testing"

	"github.com/artisoft-io/jetstore/jets/errorcode"
)

// Hooks for the external test package compute_pipes_test.
//
// jetrules_execute_rules_test.go needs a real rule engine, and the engine's
// adaptor (jetrules_native_adaptor) imports this package, so a test that uses both
// has to live in compute_pipes_test. These hooks are what it reaches the
// unexported worker through. They are compiled into this package's tests only.

// ExecuteRulesForTest calls executeRules, unchanged.
func (ctx *JrPoolWorker) ExecuteRulesForTest(inputRecords *[]any, resultCh chan JetrulesWorkerResult) error {
	return ctx.executeRules(inputRecords, resultCh)
}

// ErrorCountForTest is the worker's running count of failed rule executions,
// which max_error_count is compared against.
func (ctx *JrPoolWorker) ErrorCountForTest() int {
	return ctx.errorCount
}

// NewBuilderContextForTest is a BuilderContext carrying what NewProcessError and
// the jetrules worker read from it: the run's pipeline_execution_status key, its
// session id, and the step's configuration (nil for none).
func NewBuilderContextForTest(peKey int, sessionId string, cpConfig *ComputePipesConfig) *BuilderContext {
	return &BuilderContext{peKey: peKey, sessionId: sessionId, cpConfig: cpConfig}
}

// CountRowErrorsForTest gives the BuilderContext a node's count of errors, as
// ProcessFilesAndReportStatus does, and returns it.
func (ctx *BuilderContext) CountRowErrorsForTest() *RowErrorCounts {
	ctx.chResults = &ChannelResults{RowErrors: countsByFixedCode()}
	return ctx.chResults.RowErrors
}

// countsByFixedCode is a node's count of errors with a catalogue that has no row,
// so an error gets JetStore's fixed code or reads uncatalogued.
func countsByFixedCode() *RowErrorCounts {
	c := &RowErrorCounts{}
	c.codes.catalogue.Store(errorcode.NewCatalogue(nil))
	return c
}

// CheckCodeTotalsForTest checks that counts gives codes, and that it is complete.
func CheckCodeTotalsForTest(t *testing.T, counts *RowErrorCounts, codes map[string]int64) {
	t.Helper()
	got, ok := counts.CodeTotals()
	if !ok || got.Partial || !maps.Equal(got.Codes, codes) {
		t.Errorf("the errors by code are %+v (%v), want %v", got, ok, codes)
	}
}

// ExtractRowsBothWaysForTest builds the row of every subject of className in
// rdfSession twice: by columnReader's one pass over the subject's triples, and by
// one FindSP per column, which is how extraction read them before the single-pass
// reader. keyed reports that the pass was used, i.e. the engine's nodes have identity
// keys. column2RdfType is what a pipeline takes from the class's domain properties.
func ExtractRowsBothWaysForTest(rdfSession JetRdfSession, className string, columns []string,
	multiValue map[string]bool, column2RdfType map[string]string,
	encodings map[string]*JrSpecialColumnEncoding) (pass, each [][]any, keyed bool) {
	ctx := &JrPoolWorker{
		config:                   &JetrulesSpec{CurrentSourcePeriod: 1},
		multiValueDataProperties: multiValue,
		column2RdfType:           column2RdfType,
	}
	outChannel := &JetrulesOutputChan{ClassName: className, JrColumnEncodings: encodings}
	rm := rdfSession.GetResourceManager()
	var subjects []RdfNode
	itor := rdfSession.FindSPO(nil, rdfSession.JetResources().Rdf__type, rm.NewResource(className))
	for !itor.IsEnd() {
		subjects = append(subjects, itor.GetSubject())
		itor.Next()
	}
	itor.Release()
	cols := newColumnReader(columns, outChannel)
	cols.bind(rdfSession)
	keyed = cols.slotOf != nil
	for _, s := range subjects {
		pass = append(pass, ctx.entityRow(rdfSession, s, columns, cols, 1, outChannel))
	}
	cols.slotOf = nil
	for _, s := range subjects {
		each = append(each, ctx.entityRow(rdfSession, s, columns, cols, 1, outChannel))
	}
	return pass, each, keyed
}

// SetOptimizerStatsForTest gives the worker the statistics a step with
// optimizer_statistics on gives its pool's workers.
func (ctx *JrPoolWorker) SetOptimizerStatsForTest(st *OptimizerStats) {
	ctx.stats = st
}

// WriteOptimizerStatsPartialForTest writes st as the node's partial file, as the
// pool manager does when the node's workers are done.
func WriteOptimizerStatsPartialForTest(processName, sessionId, jetsPartition string, nodeId int, st *OptimizerStats) error {
	ctx := &BuilderContext{processName: processName, sessionId: sessionId, jetsPartition: jetsPartition, nodeId: nodeId}
	return ctx.writeOptimizerStatsPartial(st)
}

// SetDoneForTest gives the BuilderContext the step's done and error channels,
// which the jetrules pool manager and its workers read.
func (ctx *BuilderContext) SetDoneForTest(done chan struct{}, errCh chan error) {
	ctx.done = done
	ctx.errCh = errCh
}

// NewJetrulesPipeForTest is the jetrules step over a pool manager, as the fan-out
// drives it: Apply for each bundle, then Finally. It holds no engine, so Finally
// releases none; the test releases its own.
func NewJetrulesPipeForTest(mgr *JrPoolManager, done chan struct{}) *JetrulesTransformationPipe {
	return &JetrulesTransformationPipe{jrPoolManager: mgr, doneCh: done}
}
