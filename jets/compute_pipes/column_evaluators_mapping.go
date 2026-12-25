package compute_pipes

import (
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/artisoft-io/jetstore/jets/cleansing_functions"
	"github.com/artisoft-io/jetstore/jets/utils"
)

// TransformationColumnSpec Type map
type mapColumnEval struct {
	mapConfig    *mapColumnConfig
	cleansingCtx *cleansing_functions.CleansingFunctionContext
	// perRecord is true when the evaluator writes one record per input record
	// (map_record), and false when it accumulates into a value kept across
	// records (aggregate, map_reduce). See Update for what it changes.
	perRecord bool
	// asArray is whether the output column is an array data property, for a
	// cleansing function that returns several values (sliceCleansingFunctions):
	// nil when that is not known. See sliceTargetArity.
	asArray *bool
}

// sliceCleansingFunctions are the cleansing functions that return several
// values, a []string.
var sliceCleansingFunctions = map[string]bool{
	"split_on":        true,
	"unique_split_on": true,
	"slice_input":     true,
}

// sliceTargetArity is whether output column outputName is an array data
// property of the workspace, or nil when it is not a data property or the
// workspace's properties cannot be read. A map column whose cleansing function
// returns several values casts them with it (CastToRdfType): all of them for an
// array property, the first for a single-valued one, and, when it is not known,
// all of them when there are several. It names a split into a single-valued
// property in the log, since that keeps one value of several.
func sliceTargetArity(outputName, cleansingFunction string) *bool {
	dpMap, err := GetWorkspaceDataProperties()
	if err != nil || dpMap == nil {
		return nil
	}
	dp := dpMap[outputName]
	if dp == nil {
		return nil
	}
	if !dp.AsArray && cleansingFunction != "slice_input" {
		log.Printf("WARNING map column %s: %s into a single-valued property keeps the first of its values",
			outputName, cleansingFunction)
	}
	return new(dp.AsArray)
}

// markPerRecord tells a map column evaluator that it writes one record per input
// record, as in map_record. Other evaluators are left as they are.
func markPerRecord(ce TransformationColumnEvaluator) {
	if me, ok := ce.(*mapColumnEval); ok {
		me.perRecord = true
	}
}

type mapColumnConfig struct {
	// inputColumn is the column's input column, "" when it has none
	inputColumn  string
	inputPos     int
	outputPos    int
	outputName   string
	defaultValue any
	mapConfig    *MapExpression
	// codeBeforeCast is true when the code value mapping applies before the
	// cast: the column has one and its rdf_type is not text (see Update).
	codeBeforeCast bool
}

// mappingColumnError is the error a map column returns for a value it rejects
// with the configured err_msg or the cleansing function's message. Its Error is
// the form every operator that reports a map column's error has always written,
// and it stays that form: the inference operators store it inside their own
// message. map_record, which stores the column's error as its whole message,
// writes namedMessage instead (see mapRecordErrorMessage).
type mappingColumnError struct {
	inputColumn string
	outputName  string
	outputPos   int
	detail      string
}

func (e *mappingColumnError) Error() string {
	return fmt.Sprintf("error mapping column at output position %d: %s", e.outputPos, e.detail)
}

// namedMessage is Error with the output column's name, as configured, before
// its position.
func (e *mappingColumnError) namedMessage() string {
	return fmt.Sprintf("error mapping column %s at output position %d: %s", e.outputName, e.outputPos, e.detail)
}

func (e *mappingColumnError) InputColumn() string { return e.inputColumn }

func (config *mapColumnConfig) columnError(detail string) error {
	return &mappingColumnError{inputColumn: config.inputColumn, outputName: config.outputName,
		outputPos: config.outputPos, detail: detail}
}

// mappingCastError is the error a map column returns for a value its cast
// rejects. It keeps the cast's message and carries the input column.
type mappingCastError struct {
	inputColumn string
	rdfType     string
	err         error
}

func (e *mappingCastError) Error() string {
	return fmt.Sprintf("while casting value to rdf type '%s': %v", e.rdfType, e.err)
}
func (e *mappingCastError) Unwrap() error       { return e.err }
func (e *mappingCastError) InputColumn() string { return e.inputColumn }

// inputColumnError is a column evaluator's error that knows the input column
// it is about, "" when the column has none.
type inputColumnError interface {
	error
	InputColumn() string
}

// Update maps one column. The rules, in the order they apply:
//
//   - The input value is present when it is not nil. A present value is passed
//     through the cleansing function if any, cast to rdf_type, and mapped by the
//     code value mapping if any. For an rdf_type other than text the code value
//     mapping applies before the cast instead, so a code reaches a bool, a
//     number or a date as the value it is mapped to, and the default, already
//     of the rdf_type, is not mapped.
//   - A present value is rejected when the cleansing function reports an error or
//     the cast fails. It is empty when it is blank (empty or only white space)
//     before or after cleansing, when the cast yields nil, or when the code value
//     mapping yields a blank string. A map never outputs a blank string.
//   - A rejected or empty value is replaced by the default when one is defined,
//     which is not an error. Without a default it is replaced by null, written to
//     the output; a rejection returns its error, and an empty value returns the
//     err_msg error when err_msg is set. map_record's on_error policy then applies.
//   - An absent input (nil) takes the default when one is defined. Without a
//     default the output is left as it is, and the err_msg error is returned when
//     err_msg is set.
//   - When the evaluator accumulates across records (aggregate, map_reduce, ie
//     not perRecord), a rejected or empty value is skipped instead: the output
//     keeps the value an earlier record gave it, nothing is written, not even the
//     default, and no error is returned. One record whose value fails the cast
//     must not reset the accumulated value to null or to the default part way
//     through, and an error would stop the step, since these pipes have no
//     on_error policy. This is the case the "don't overwrite with nil" rule was
//     written for.
//
// Why an absent input and an empty value differ. Leaving the output alone for an
// absent input is what lets several map columns fall back onto one output: the
// first one with an input value wins, and a later column whose input is missing
// does not erase it. An empty or rejected value is different, because the input
// had a value: when map_record updates its input record in place (no new_record)
// and the column maps onto itself, the output position still holds that raw
// value, so leaving it alone would let the value the map just emptied or rejected
// flow downstream unchanged.
func (ctx *mapColumnEval) Update(currentValue *[]any, input *[]any) error {
	if currentValue == nil || input == nil {
		return fmt.Errorf("error mapColumnEval.update cannot have nil currentValue or input")
	}
	var inputVal, outputVal any
	var err error
	config := ctx.mapConfig
	mapConfig := config.mapConfig
	if config.inputPos >= 0 {
		inputVal = (*input)[config.inputPos]
	}
	if inputVal == nil {
		// Absent input
		if config.defaultValue != nil {
			outputVal = blankToNil(ctx.mappedDefault())
			if outputVal != nil {
				(*currentValue)[config.outputPos] = outputVal
				return nil
			}
		}
		// No default: don't overrite currentValue with nil (fallback chains, see above)
		if mapConfig.ErrMsg != "" {
			return config.columnError(mapConfig.ErrMsg)
		}
		return nil
	}

	// Present input
	inputV, ok := inputVal.(string)
	if !ok {
		// humm, was expecting a string
		inputV = fmt.Sprintf("%v", inputVal)
	}
	if strings.TrimSpace(inputV) != "" {
		outputVal = inputV
		if mapConfig.CleansingFunction != "" {
			var errMsg string
			outputVal, errMsg =
				ctx.cleansingCtx.ApplyCleasingFunction(mapConfig.CleansingFunction,
					mapConfig.Argument, inputV, input)
			if len(errMsg) > 0 {
				// Not logged here: the error is returned, and map_record logs and
				// reports it under its max_error_count cap
				outputVal = nil
				err = config.columnError(errMsg)
			}
		}
		outputVal = blankToNil(outputVal)
		if outputVal != nil && config.codeBeforeCast {
			outputVal = blankToNil(ctx.applyCodeValueMapping(outputVal))
		}
		if outputVal != nil {
			// Cast to rdf type; several values by the output's arity, see sliceTargetArity
			outputVal, err = CastToRdfType(outputVal, mapConfig.RdfType, ctx.asArray)
			if err != nil {
				err = &mappingCastError{inputColumn: config.inputColumn, rdfType: mapConfig.RdfType, err: err}
				outputVal = nil
			}
		}
		if outputVal != nil && !config.codeBeforeCast {
			outputVal = blankToNil(ctx.applyCodeValueMapping(outputVal))
		}
	}
	if outputVal == nil && !ctx.perRecord {
		// Accumulating across records: skip the rejected or empty value, keep the
		// value accumulated so far (see above)
		return nil
	}
	if outputVal == nil {
		// Rejected or empty: use the default, else null
		if config.defaultValue != nil {
			outputVal = blankToNil(ctx.mappedDefault())
			if outputVal != nil {
				// The default stands in for the rejected or empty value: not an error
				err = nil
			}
		}
		if outputVal == nil && err == nil && mapConfig.ErrMsg != "" {
			err = config.columnError(mapConfig.ErrMsg)
		}
	}
	// Written even when nil, so the raw input does not pass through
	(*currentValue)[config.outputPos] = outputVal
	return err
}

// applyCodeValueMapping maps value with the code value mapping when one is
// defined, each of its values when it has several: a []string, as a cleansing
// function that returns several values gives, before the cast, and a []any, as
// the cast makes of it, after (rdf_type text). Until 2026-12-24 a []any was
// mapped as one code, its values formatted together.
//
// After the cast a value mapped to a blank is dropped, as the cast drops a blank
// before it, and what is left has the cast's shape: null for no value, and one
// value alone when the output's arity is not known (CastSliceToRdfType).
func (ctx *mapColumnEval) applyCodeValueMapping(value any) any {
	if value == nil || ctx.mapConfig.mapConfig.CodeValueMapping == nil {
		return value
	}
	switch values := value.(type) {
	case []string:
		mapped := make([]string, len(values))
		for i, v := range values {
			mapped[i] = ctx.mapCode(v)
		}
		return mapped
	case []any:
		mapped := make([]any, 0, len(values))
		for _, v := range values {
			if v == nil {
				continue
			}
			if code := blankToNil(ctx.mapCode(v)); code != nil {
				mapped = append(mapped, code)
			}
		}
		switch {
		case len(mapped) == 0:
			return nil
		case len(mapped) == 1 && ctx.asArray == nil:
			return mapped[0]
		}
		return mapped
	}
	return ctx.mapCode(value)
}

// mapCode maps one value. A value not in the mapping takes the __DEFAULT__ entry
// if any, else is kept as is.
func (ctx *mapColumnEval) mapCode(value any) string {
	cvm := ctx.mapConfig.mapConfig.CodeValueMapping
	valueStr, ok := value.(string)
	if !ok {
		// humm, expecting a string
		valueStr = fmt.Sprintf("%v", value)
	}
	mappedVal, ok := cvm[valueStr]
	if !ok {
		// Look for default value in code value mapping
		mappedVal, ok = cvm["__DEFAULT__"]
		if !ok {
			// No mapping found, use the original value as output
			mappedVal = valueStr
		}
	}
	return mappedVal
}

// mappedDefault is the column's default, mapped by the code value mapping when
// the mapping applies after the cast (rdf_type text). Otherwise the default is of
// the rdf_type already, and is not mapped.
func (ctx *mapColumnEval) mappedDefault() any {
	if ctx.mapConfig.codeBeforeCast {
		return ctx.mapConfig.defaultValue
	}
	return ctx.applyCodeValueMapping(ctx.mapConfig.defaultValue)
}

// blankToNil returns nil for a string that is empty or only white space, so a
// map never outputs a blank string.
func blankToNil(value any) any {
	if s, ok := value.(string); ok && strings.TrimSpace(s) == "" {
		return nil
	}
	return value
}

func (ctx *mapColumnEval) Done(currentValue *[]any) error {
	return nil
}

func (ctx *BuilderContext) BuildMapTCEvaluator(source *InputChannel, outCh *OutputChannel,
	spec *TransformationColumnSpec) (TransformationColumnEvaluator, error) {

	if spec == nil || spec.MapExpr == nil {
		return nil, fmt.Errorf("error: Type map must have MapExpr != nil")
	}
	var defaultValue any
	var err error
	meRdfType := spec.MapExpr.RdfType
	meDefault := spec.MapExpr.Default
	if meDefault == "" {
		defaultValue = nil
	} else {
		switch meRdfType {
		case "int", "bool":
			switch meDefault {
			case "true", "TRUE":
				defaultValue = 1
			case "false", "FALSE":
				defaultValue = 0
			default:
				defaultValue, err = utils.String2Int(meDefault)
				if err != nil {
					return nil, err
				}
			}
		case "double", "float64":
			defaultValue, err = strconv.ParseFloat(meDefault, 64)
			if err != nil {
				return nil, err
			}
		case "string", "text":
			defaultValue = meDefault

		case "date":
			temp, err := ParseDate(meDefault)
			if err != nil || temp == nil {
				log.Println("default value is not date:", meDefault)
				defaultValue = nil
				err = nil
			} else {
				defaultValue = *temp
			}
		case "datetime":
			temp, err := ParseDatetime(meDefault)
			if err != nil || temp == nil {
				log.Println("default value is not datetime:", meDefault)
				defaultValue = nil
				err = nil
			} else {
				defaultValue = *temp
			}

		case "int64", "long", "uint", "uint64":
			defaultValue, err = utils.String2Int(meDefault)
			if err != nil {
				return nil, err
			}
		}
	}
	// A code value mapping applies before the cast for an rdf_type other than
	// text (see Update). Until 2026-12-10 it was refused for one.
	codeBeforeCast := spec.MapExpr.CodeValueMapping != nil &&
		len(meRdfType) > 0 && meRdfType != "text" && meRdfType != "string"
	expr := *spec.Expr
	inputPos, ok := (*source.Columns)[expr]
	if !ok {
		// Check for special jetstore properties
		if len(expr) == 0 || expr == "jets:key" {
			// Assign to nil when column not on input
			inputPos = -1
		} else {
			return nil, fmt.Errorf("mapping column: error column %s not found in input source %s", expr, source.Name)
		}
	}
	outputPos, ok := (*outCh.Columns)[spec.Name]
	if !ok {
		return nil, fmt.Errorf("mapping column: error column %s not found in output source %s", spec.Name, outCh.Name)
	}
	// Check the cleansing function and its argument now, so a misconfigured
	// column fails the step before its first record rather than on its first
	// non-blank value. The parsed argument stays in the context for the records.
	cleansingCtx := cleansing_functions.NewCleansingFunctionContext(source.Columns)
	if err := cleansingCtx.CheckFunction(spec.MapExpr.CleansingFunction, spec.MapExpr.Argument); err != nil {
		return nil, fmt.Errorf("mapping column %s (input column '%s'): %v", spec.Name, expr, err)
	}
	var asArray *bool
	if sliceCleansingFunctions[spec.MapExpr.CleansingFunction] {
		asArray = sliceTargetArity(spec.Name, spec.MapExpr.CleansingFunction)
	}
	return &mapColumnEval{
		asArray: asArray,
		mapConfig: &mapColumnConfig{
			inputColumn:    expr,
			inputPos:       inputPos,
			outputPos:      outputPos,
			outputName:     spec.Name,
			defaultValue:   defaultValue,
			mapConfig:      spec.MapExpr,
			codeBeforeCast: codeBeforeCast},
		cleansingCtx: cleansingCtx,
	}, nil
}
