package compute_pipes

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
	"github.com/artisoft-io/jetstore/jets/utils"
)

// map_record TransformationSpec implementing PipeTransformationEvaluator interface
// map_record: each input record is mapped to the output

type MapRecordTransformationPipe struct {
	source           *InputChannel
	outputCh         *OutputChannel
	columnEvaluators []TransformationColumnEvaluator
	// columns names the column of each evaluator, for its error rows
	columns []mapRecordColumn
	// pending are the current record's errors, reported once its key is known
	pending             []mapRecordError
	onError             string
	maxErrorCount       int
	errorCount          int
	errorOutputCh       *OutputChannel
	spec                *TransformationSpec
	currentSourcePeriod int
	sourcePeriodType    string
	doneCh              chan struct{}
	builderContext      *BuilderContext
	// span tracks the dates of map_record_config.calculate_span_of; nil when
	// the step names no span column.
	span *spanTracker
	// window is map_record_config.retain_window; nil when the step names none.
	window *retainWindow
}

// mapRecordErrorPrefix starts every message map_record writes to its error
// channel, so a stored row says which operator wrote it whatever the column
// evaluator's own message is.
const mapRecordErrorPrefix = "map_record: "

// mapRecordErrorMessage is the message map_record stores for a column
// evaluator's error: the error's own text, after mapRecordErrorPrefix. A map
// column's rejection names the output column as well as its position. The
// evaluators are shared with other operators, which keep writing their errors
// as they always have, so the prefix and the name are added here and not where
// the errors are made.
func mapRecordErrorMessage(err error) string {
	msg := err.Error()
	if mce, ok := err.(*mappingColumnError); ok {
		msg = mce.namedMessage()
	}
	if strings.HasPrefix(msg, mapRecordErrorPrefix) {
		return msg
	}
	return mapRecordErrorPrefix + msg
}

// mapRecordColumn is what an error row says of the column an evaluator writes.
type mapRecordColumn struct {
	output string
	// input is the input column, "" when the evaluator does not read one column
	input string
}

func newMapRecordColumn(spec *TransformationColumnSpec) mapRecordColumn {
	c := mapRecordColumn{output: spec.Name}
	if strings.EqualFold(spec.Type, "select") && spec.Expr != nil {
		c.input = *spec.Expr
	}
	return c
}

// mapRecordError is an error row to write: its input_column and error_message.
type mapRecordError struct {
	inputColumn, msg string
}

// columnError is the error row of evaluator i's error. Its input column is the
// one the error names (a map column's, or a map column's inside a case), else
// the evaluator's. The message ends with the output column's name when it does
// not have it already; the end, so that the catalogue's match on a message's
// head reads as before.
func (ctx *MapRecordTransformationPipe) columnError(i int, err error) mapRecordError {
	e := mapRecordError{msg: mapRecordErrorMessage(err)}
	var column mapRecordColumn
	if i < len(ctx.columns) {
		column = ctx.columns[i]
	}
	if ice, ok := errors.AsType[inputColumnError](err); ok {
		e.inputColumn = ice.InputColumn()
	} else {
		e.inputColumn = column.input
	}
	if _, named := err.(*mappingColumnError); !named && column.output != "" {
		e.msg = fmt.Sprintf("%s (column %s)", e.msg, column.output)
	}
	return e
}

// recordJetsKey is the jets:key an error row gives a record: the key the output
// record has, or would have had when on_error keeps it out of the output. That is
// the output's jets:key once the columns are mapped, or rowHash when the output
// has a class and no column gave it a key. Without either it is the input
// record's jets:key, and null when the input has none. next is the first
// evaluator that did not run (on_error fail stops at the first error): rowHash
// is not the record's key when one of those gives it.
func (ctx *MapRecordTransformationPipe) recordJetsKey(currentValues, input []any, rowHash string, next int) sql.NullString {
	keyOf := func(columns *map[string]int, record []any) (string, bool) {
		if columns == nil {
			return "", false
		}
		pos, ok := (*columns)["jets:key"]
		if !ok || pos >= len(record) {
			return "", false
		}
		if record[pos] == nil {
			return "", true
		}
		return strings.TrimSpace(fmt.Sprintf("%v", record[pos])), true
	}
	key, hasKeyColumn := keyOf(ctx.outputCh.Columns, currentValues)
	if key == "" && hasKeyColumn && rowHash != "" {
		key = rowHash
		for i := next; i < len(ctx.columns); i++ {
			if ctx.columns[i].output == "jets:key" {
				key = ""
			}
		}
	}
	if key == "" {
		key, _ = keyOf(ctx.source.Columns, input)
	}
	return sql.NullString{String: key, Valid: key != ""}
}

// reportPending reports the record's errors, with the record's key.
func (ctx *MapRecordTransformationPipe) reportPending(currentValues, input []any, rowHash string, next int) {
	if len(ctx.pending) == 0 {
		return
	}
	key := ctx.recordJetsKey(currentValues, input, rowHash, next)
	for _, e := range ctx.pending {
		ctx.reportRowError(e, key)
	}
	ctx.pending = ctx.pending[:0]
}

// Implementing interface PipeTransformationEvaluator
func (ctx *MapRecordTransformationPipe) Apply(input *[]any) error {
	if input == nil {
		return fmt.Errorf("error: input is nil in MapRecordTransformationPipe.Apply")
	}
	var currentValues *[]any
	var inBytes []byte
	var rowHash string
	var hasClassName bool
	// Debug logging of input record
	if ctx.spec.MapRecordConfig != nil && ctx.spec.MapRecordConfig.IsDebug {
		data, err := utils.ZipSlices(ctx.source.Config.Columns, *input)
		if err != nil {
			return fmt.Errorf("while zipping input columns and values for debug logging: %v", err)
		}
		inBytes, _ = json.Marshal(data)
		log.Println()
		log.Printf("MapRecordTransformationPipe input (zipped): %s", string(inBytes))
		log.Println()
	}

	// Compute the row hash for the input record if the output channel has a class name
	// so we can use the hash as jets:key
	if ctx.outputCh.Config.ClassName != "" {
		rowHash = ComputeRowHash((*input), ctx.currentSourcePeriod)
		hasClassName = true
	}

	if ctx.spec.NewRecord {
		v := make([]any, len(ctx.outputCh.Config.Columns))
		currentValues = &v
	} else {
		currentValues = input
	}
	// Apply the column transformation for each column
	hadError := false
	for i := range ctx.columnEvaluators {
		err := ctx.columnEvaluators[i].Update(currentValues, input)
		if err != nil {
			hadError = true
			ctx.pending = append(ctx.pending, ctx.columnError(i, err))
			if ctx.onError == OnErrorFail {
				ctx.reportPending(*currentValues, *input, rowHash, i+1)
				return fmt.Errorf("error while applying column transformation: %v", err)
			}
		}
	}
	ctx.reportPending(*currentValues, *input, rowHash, len(ctx.columnEvaluators))
	if hadError && ctx.onError == OnErrorDrop {
		// on_error: drop - do not send the failed record to the output
		return nil
	}
	if !ctx.spec.NewRecord {
		// resize the slice in case we're dropping column on the output
		if len(*currentValues) > len(ctx.outputCh.Config.Columns) {
			*currentValues = (*currentValues)[:len(ctx.outputCh.Config.Columns)]
		}
	}
	if hasClassName {
		// Set rdf:type to output channel class name if it's not set by the mapping
		typeIdx, ok := (*ctx.outputCh.Columns)["rdf:type"]
		if ok && (*currentValues)[typeIdx] == nil {
			(*currentValues)[typeIdx] = fmt.Sprintf(`{"%s"}`, ctx.outputCh.Config.ClassName)
		}
		// Set jets:key to output channel class name if it's not set by the mapping
		keyIdx, ok := (*ctx.outputCh.Columns)["jets:key"]
		if ok && (*currentValues)[keyIdx] == nil {
			(*currentValues)[keyIdx] = rowHash
		}
	}

	// The span observes the record as delivered, then the retain window
	// decides whether it goes on.
	if ctx.span != nil {
		ctx.span.observe(*currentValues)
	}
	if ctx.window != nil && !ctx.window.decide(*currentValues) {
		return nil
	}

	var outBytes []byte
	// Debug logging of output record
	if ctx.spec.MapRecordConfig != nil && ctx.spec.MapRecordConfig.IsDebug {
		data, err := utils.ZipSlices(ctx.outputCh.Config.Columns, *currentValues)
		if err != nil {
			return fmt.Errorf("while zipping output columns and values for debug logging: %v", err)
		}
		outBytes, _ = json.Marshal(data)
		log.Printf("MapRecordTransformationPipe output (zipped): %s", string(outBytes))
		log.Println()
	}

	// Send the result to output
	select {
	case ctx.outputCh.Channel <- *currentValues:
	case <-ctx.doneCh:
		log.Printf("MapRecordTransformationPipe writing to '%s' interrupted", ctx.outputCh.Name)
		return nil
	}
	return nil
}

// reportRowError writes a row error to the error channel, when there is one, and
// logs it, up to max_error_count.
func (ctx *MapRecordTransformationPipe) reportRowError(e mapRecordError, rowJetsKey sql.NullString) {
	ctx.errorCount++
	msg := e.msg
	ctx.builderContext.countRowError(ctx.errorOutputCh, "map_record", msg)
	switch {
	case ctx.errorCount <= ctx.maxErrorCount:
		log.Printf("mapping error: %s", msg)
		if ctx.errorOutputCh != nil {
			peRow := ctx.builderContext.NewProcessError("map_record")
			peRow.ErrorMessage = msg
			peRow.RowJetsKey = rowJetsKey
			if len(e.inputColumn) > 0 {
				peRow.InputColumn = sql.NullString{String: e.inputColumn, Valid: true}
			}
			peRow.write2Chan(ctx.errorOutputCh, ctx.doneCh)
		}
	case ctx.errorCount == ctx.maxErrorCount+1:
		log.Printf("map_record: reached max_error_count (%d), stop reporting errors", ctx.maxErrorCount)
	default:
		if ctx.spec.MapRecordConfig != nil && ctx.spec.MapRecordConfig.IsDebug {
			log.Printf("mapping error: %s", msg)
		}
	}
}

// reportRowIssue is the sink of the column evaluators' row issues (see
// column_evaluators_row_issues.go): reported as an error, but without the
// on_error policy, since the record was evaluated and goes on.
func (ctx *MapRecordTransformationPipe) reportRowIssue(inputColumn, msg string) {
	ctx.pending = append(ctx.pending, mapRecordError{inputColumn: inputColumn, msg: mapRecordErrorMessage(errors.New(msg))})
}

func (ctx *MapRecordTransformationPipe) Done() error {
	if ctx.span != nil && ctx.builderContext != nil && ctx.builderContext.chResults != nil {
		ctx.builderContext.chResults.InputSpan.merge(ctx.span)
	}
	if ctx.window != nil && ctx.builderContext != nil && ctx.builderContext.chResults != nil {
		ctx.builderContext.chResults.RetainWindow.merge(ctx.window)
	}
	return nil
}

func (ctx *MapRecordTransformationPipe) Finally() {
	// Note - closing the error channel is moved with closing all the output channels in
	// the pipe_executor_fan_out.go and pipe_executor_fsplitter.go
}

func (ctx *BuilderContext) NewMapRecordTransformationPipe(source *InputChannel, outputCh *OutputChannel,
	spec *TransformationSpec) (*MapRecordTransformationPipe, error) {

	config := spec.MapRecordConfig
	// Prepare the column evaluators
	columnEvaluators := make([]TransformationColumnEvaluator, 0, len(spec.Columns))
	columns := make([]mapRecordColumn, 0, len(spec.Columns))
	// The mapping rows and their table, kept to check the retain window's column
	var inputMappingItems []InputMappingExpr
	var fileMappingTableName string
	// Check if we use the mapping spec from jetstore ui
	if config != nil && len(config.FileMappingTableName) > 0 {
		// Apply environment variable substitution
		fileMappingTableName = utils.ReplaceEnvVars(config.FileMappingTableName, ctx.env)
		// Load the mapping spec from jetsapi.process_mapping
		var err error
		inputMappingItems, err = GetInputMapping(ctx.dbpool, ctx.peKey, fileMappingTableName)
		if err != nil {
			return nil, fmt.Errorf("while getting mapping details from jetstore db: %v", err)
		}
		if len(inputMappingItems) == 0 {
			return nil, fmt.Errorf("error: no mapping items found in jetstore db for mapping table: %s",
				fileMappingTableName)
		}
		codeValueMapping, err := GetCodeValueMapping(ctx.dbpool, fileMappingTableName)
		if err != nil {
			return nil, fmt.Errorf("while getting code value mapping details from jetstore db: %v", err)
		}
		if config.IsDebug {
			log.Printf("MapRecordTransformationPipe loading %d mapping items from mapping table: %s, with code value mapping length: %d",
				len(inputMappingItems), fileMappingTableName, len(codeValueMapping))
		}
		// Get the domain data properties from local workspace to get the rdf type
		propertyMap, err := GetWorkspaceDataProperties()
		if err != nil {
			return nil, fmt.Errorf("while getting data property details from workspace: %v", err)
		}
		// Construct the mapping column evaluators
		if config.IsDebug {
			log.Printf("*** Columns in input channel: %v", source.Config.Columns)
			log.Printf("*** Columns in output channel: %v", outputCh.Config.Columns)
		}
		var cvm map[string]string
		for i := range inputMappingItems {
			mappingExp := &inputMappingItems[i]
			node := propertyMap[mappingExp.DataProperty]
			if node == nil {
				// Check if this is a "local variable for rules", ie if it's added to the input class
				_, ok := (*outputCh.Columns)[mappingExp.DataProperty]
				if ok {
					node = &rete.PropertyNode{Type: "text"}
					log.Printf("Note: mapping expression data property '%s' is not found in workspace metastore but found in input channel columns, treating it as text type", mappingExp.DataProperty)
				} else {
					return nil, fmt.Errorf("error: property name not found in workspace metastore or input channel: %v",
						mappingExp.DataProperty)
				}
			}
			cvm = nil
			if codeValueMapping != nil {
				cvm = codeValueMapping[mappingExp.DataProperty]
			}
			ce, err := ctx.BuildMapTCEvaluator(source, outputCh, &TransformationColumnSpec{
				Name: mappingExp.DataProperty,
				Type: "map",
				Expr: &mappingExp.InputColumn.String,
				MapExpr: &MapExpression{
					CleansingFunction: mappingExp.CleansingFunctionName.String,
					Argument:          mappingExp.Argument.String,
					Default:           mappingExp.DefaultValue.String,
					ErrMsg:            mappingExp.ErrorMessage.String,
					CodeValueMapping:  cvm,
					RdfType:           node.Type,
				},
			})
			if err != nil {
				return nil, fmt.Errorf("while creating the map column evaluator (BuildMapTCEvaluator): %v", err)
			}
			markPerRecord(ce)
			columnEvaluators = append(columnEvaluators, ce)
			columns = append(columns, mapRecordColumn{output: mappingExp.DataProperty, input: mappingExp.InputColumn.String})
		}
	}
	for i := range spec.Columns {
		// log.Printf("**& build TransformationColumn[%d] of type %s for output %s", i, spec.Type, spec.Output)
		ce, err := ctx.BuildTransformationColumnEvaluator(source, outputCh, &spec.Columns[i])
		if err != nil {
			err = fmt.Errorf("while BuildTransformationColumnEvaluator (in NewMapRecordTransformationPipe) %v", err)
			log.Println(err)
			return nil, err
		}
		// map_record writes one record per input record (see mapColumnEval.Update)
		markPerRecord(ce)
		columnEvaluators = append(columnEvaluators, ce)
		columns = append(columns, newMapRecordColumn(&spec.Columns[i]))
	}

	// Get the error channel if configured
	var errorOutputCh *OutputChannel
	var err error
	if config != nil && config.ErrorChannel != nil {
		if len(config.ErrorChannel.Name) == 0 {
			return nil, fmt.Errorf("error: error_channel name cannot be empty")
		}
		if len(config.ErrorChannel.SpecName) == 0 {
			return nil, fmt.Errorf("error: error_channel spec name cannot be empty")
		}
		errorOutputCh, err = ctx.channelRegistry.GetOutputChannel(config.ErrorChannel.Name)
		if err != nil {
			return nil, err
		}
	}
	// Apply the on_error policy defaults and validate, mirroring the ollama
	// operator; fail_on_error is the legacy spelling of on_error: fail
	onError := OnErrorPassThrough
	maxErrorCount := 20
	if config != nil {
		switch {
		case len(config.OnError) > 0:
			onError = config.OnError
		case config.FailOnError:
			onError = OnErrorFail
		}
		switch onError {
		case OnErrorPassThrough, OnErrorDrop, OnErrorFail:
		default:
			return nil, fmt.Errorf("error: unknown map_record_config on_error '%s', expecting one of %s, %s, %s",
				onError, OnErrorPassThrough, OnErrorDrop, OnErrorFail)
		}
		if config.MaxErrorCount > 0 {
			maxErrorCount = config.MaxErrorCount
		}
	}
	var span *spanTracker
	if config != nil && config.CalculateSpanOf != "" {
		pos, ok := (*outputCh.Columns)[config.CalculateSpanOf]
		if !ok {
			return nil, fmt.Errorf("error: map_record_config calculate_span_of '%s' is not a column of output channel '%s'",
				config.CalculateSpanOf, outputCh.Name)
		}
		span = &spanTracker{column: config.CalculateSpanOf, pos: pos}
	}
	var window *retainWindow
	if config != nil && config.RetainWindow != nil {
		if window, err = newRetainWindow(config.RetainWindow, outputCh, ctx.env); err != nil {
			return nil, err
		}
		if spec.NewRecord {
			if err = checkRetainWindowColumnFilled(window.column, fileMappingTableName, inputMappingItems, spec.Columns); err != nil {
				return nil, err
			}
		}
	}
	currentSourcePeriod, sourcePeriodType := GetCurrentSourcePeriod(ctx.env)
	ctx.reportsRowErrors()
	pipe := &MapRecordTransformationPipe{
		span:                span,
		window:              window,
		source:              source,
		outputCh:            outputCh,
		columnEvaluators:    columnEvaluators,
		columns:             columns,
		spec:                spec,
		currentSourcePeriod: currentSourcePeriod,
		sourcePeriodType:    sourcePeriodType,
		onError:             onError,
		maxErrorCount:       maxErrorCount,
		doneCh:              ctx.done,
		errorOutputCh:       errorOutputCh,
		builderContext:      ctx,
	}
	// A record too short to have a key column is a row issue, written to the
	// error channel (see column_evaluators_row_issues.go).
	for _, ce := range columnEvaluators {
		reportRowIssuesTo(ce, pipe.reportRowIssue)
	}
	return pipe, nil
}
