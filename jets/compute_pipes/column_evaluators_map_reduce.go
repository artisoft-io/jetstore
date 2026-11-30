package compute_pipes

import (
	"bytes"
	"fmt"
	"strconv"
)

// TransformationColumnSpec Type case_expr
type mapReduceColumnEval struct {
	intermediateColumns       map[string]int
	mapOnColumnIdx            int
	altInputKey               []PreprocessingFunction
	currentIntermediateValues map[string][]any
	mapColumnEval             []TransformationColumnEvaluator
	reduceColumnEval          []TransformationColumnEvaluator
	// The columns the keys read, to name a column a record is too short to have.
	mapOnColumn keyColumn
	altColumns  []keyColumn
	// rowIssues receives a record too short to have a key column; nil reports
	// nothing (see column_evaluators_row_issues.go).
	rowIssues rowIssueSink
}

// setRowIssueSink: a record too short to have a key column is reported to sink,
// as are the row issues of the map and reduce columns.
func (ctx *mapReduceColumnEval) setRowIssueSink(sink rowIssueSink) {
	ctx.rowIssues = sink
	for _, ce := range ctx.mapColumnEval {
		reportRowIssuesTo(ce, sink)
	}
	for _, ce := range ctx.reduceColumnEval {
		reportRowIssuesTo(ce, sink)
	}
}

func (ctx *mapReduceColumnEval) Update(_ *[]any, input *[]any) error {
	if input == nil {
		return fmt.Errorf("error mapReduceColumnEval.update cannot have nil currentValue or input")
	}
	var key string
	var err error
	// A map_on column past the end of the record reads as a null, a row issue
	// (see column_evaluators_row_issues.go). Until 2026-11-29 it panicked.
	var missing []keyColumn
	inputVal := sortKeyAt(input, ctx.mapOnColumnIdx)
	if ctx.mapOnColumnIdx >= len(*input) {
		missing = append(missing, ctx.mapOnColumn)
	}
	if inputVal != nil {
		switch vv := inputVal.(type) {
		case string:
			key = vv
		case int:
			key = strconv.Itoa(vv)
		case []byte:
			key = string(vv)
		default:
			key = fmt.Sprintf("%v", vv)
		}
	}

	if inputVal == nil && ctx.altInputKey != nil {
		missing = missingKeyColumns(*input, ctx.altColumns, missing)
		// Make the alternate key to hash
		var buf bytes.Buffer
		err = makeAlternateKey(&buf, &ctx.altInputKey, "", input)
		// log.Printf("##### # mapReduceColumnEval: makeAlternateKey got: %v\n", inputVal)
		if err != nil {
			return err
		}
		key = buf.String()
	}
	reportShortRecord(ctx.rowIssues, "map_reduce", *input, missing)

	if len(key) > 0 {
		intermediateValues := ctx.currentIntermediateValues[key]
		if intermediateValues == nil {
			intermediateValues = make([]any, len(ctx.intermediateColumns))
			ctx.currentIntermediateValues[key] = intermediateValues
		}
		for i := range ctx.mapColumnEval {
			err := ctx.mapColumnEval[i].Update(&intermediateValues, input)
			if err != nil {
				return fmt.Errorf("while calling update on TransformationColumnEvaluator (map of map_reduce): %v", err)
			}
		}
	}
	return nil
}

func (ctx *mapReduceColumnEval) Done(currentValue *[]any) error {
	// Mark the map portion as done
	for _, intermediateInput := range ctx.currentIntermediateValues {
		for i := range ctx.mapColumnEval {
			err := ctx.mapColumnEval[i].Done(&intermediateInput)
			if err != nil {
				return fmt.Errorf("while calling done on TransformationColumnEvaluator (map of map_reduce): %v", err)
			}
		}
	}

	// Perform the reduce portion
	for _, intermediateInput := range ctx.currentIntermediateValues {
		for i := range ctx.reduceColumnEval {
			err := ctx.reduceColumnEval[i].Update(currentValue, &intermediateInput)
			if err != nil {
				return fmt.Errorf("while calling update on TransformationColumnEvaluator (reduce of map_reduce): %v", err)
			}
		}
	}
	for i := range ctx.reduceColumnEval {
		err := ctx.reduceColumnEval[i].Done(currentValue)
		if err != nil {
			return fmt.Errorf("while calling done on TransformationColumnEvaluator (reduce of map_reduce): %v", err)
		}
	}
	// for k,v := range ctx.currentIntermediateValues {
	// 	log.Println("**!@@ MAP REDUCE intermediate values by key",k,": ",v)
	// }
	return nil
}

func (ctx *BuilderContext) BuildMapReduceTCEvaluator(source *InputChannel, outCh *OutputChannel,
	spec *TransformationColumnSpec) (TransformationColumnEvaluator, error) {

	if spec == nil || spec.MapOn == nil || len(spec.ApplyMap) == 0 || len(spec.ApplyReduce) == 0 {
		return nil, fmt.Errorf("error: Type map_reduce must have MapOn, ApplyMap and ApplyReduce not empty")
	}
	var err error
	mapOnColumnIdx, ok := (*source.Columns)[*spec.MapOn]
	if !ok {
		return nil, fmt.Errorf("error column %s not found in input source %s", *spec.MapOn, source.Name)
	}
	var altInputKey []PreprocessingFunction
	if len(spec.AlternateMapOn) > 0 {
		altInputKey, err = ParsePreprocessingExpressions(spec.AlternateMapOn, true, source.Columns)
		if err != nil {
			return nil, fmt.Errorf("buildMapReduceEvaluator: %v in source name %s", err, source.Name)
		}
	}

	intermediateColumns := make(map[string]int)
	for i := range spec.ApplyMap {
		intermediateColumns[spec.ApplyMap[i].Name] = i
	}

	mapColumnEval := make([]TransformationColumnEvaluator, len(spec.ApplyMap))
	intermediateOutputChannel := &OutputChannel{
		Columns: &intermediateColumns,
		Config: &ChannelSpec{
			Name:      "map_reduce.intermediateOutputChannel",
			ClassName: source.Config.ClassName,
		},
	}
	for i := range spec.ApplyMap {
		mapColumnEval[i], err = ctx.BuildTransformationColumnEvaluator(source, intermediateOutputChannel, &spec.ApplyMap[i])
		if err != nil {
			return nil,
				fmt.Errorf("while building Column Transformation Evaluator (map of map_reduce) for column %s: %v", spec.ApplyMap[i].Name, err)
		}
	}

	reduceColumnEval := make([]TransformationColumnEvaluator, len(spec.ApplyReduce))
	intermediateInputChannel := &InputChannel{
		Columns: &intermediateColumns,
		Config: &ChannelSpec{
			Name:      "map_reduce.intermediateInputChannel",
			ClassName: source.Config.ClassName,
		},
	}
	for i := range spec.ApplyReduce {
		reduceColumnEval[i], err = ctx.BuildTransformationColumnEvaluator(intermediateInputChannel, outCh, &spec.ApplyReduce[i])
		if err != nil {
			return nil,
				fmt.Errorf("while building Column Transformation Evaluator (reduce of map_reduce) for column %s: %v", spec.ApplyReduce[i].Name, err)
		}
	}

	return &mapReduceColumnEval{
		mapOnColumnIdx:            mapOnColumnIdx,
		altInputKey:               altInputKey,
		intermediateColumns:       intermediateColumns,
		currentIntermediateValues: make(map[string][]any),
		mapColumnEval:             mapColumnEval,
		reduceColumnEval:          reduceColumnEval,
		mapOnColumn:               keyColumn{name: *spec.MapOn, pos: mapOnColumnIdx},
		altColumns:                keyColumnsOf(altInputKey, source.Columns),
	}, nil
}
