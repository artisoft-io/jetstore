package compute_pipes

import (
	"fmt"
	"log"
	"strconv"
	"time"
)

// maxAggregateRejectsLogged is how many ignored values an aggregate column logs
// before it stops reporting them.
const maxAggregateRejectsLogged = 10

// aggregateRejects reports the values an aggregate column ignores.
//
// An aggregate (sum, min, max, avrg) ignores a value it cannot convert to its
// rdf type, or cannot add to or compare with the value it holds, rather than
// failing the pipeline: invalid input is nullified, as a map column does with
// a value that fails its cast. This happens with bad data, and also when the
// branches of a case write one output column as different types, so that a
// value of one type meets a value of another held from an earlier record.
// The value held is left as it was, so a run in which every value is
// accepted gives the same result as before.
type aggregateRejects struct {
	op     string
	column string
	count  int
}

func (r *aggregateRejects) reject(value any, err error) {
	r.count++
	switch {
	case r.count <= maxAggregateRejectsLogged:
		log.Printf("%s aggregate on column '%s': value ignored: %v (%T): %v", r.op, r.column, value, value, err)
	case r.count == maxAggregateRejectsLogged+1:
		log.Printf("%s aggregate on column '%s': more than %d values ignored, stop reporting them",
			r.op, r.column, maxAggregateRejectsLogged)
	}
}

// skipRow reports a row an aggregate column skips because its where cannot
// be evaluated for that row, as when the where compares a text value that does
// not read as a number. Such a row does not match the where, as a value that
// fails its cast is nullified: invalid input never fails the pipeline.
func (r *aggregateRejects) skipRow(err error) {
	r.count++
	switch {
	case r.count <= maxAggregateRejectsLogged:
		log.Printf("%s aggregate on column '%s': row skipped, its where cannot be evaluated: %v", r.op, r.column, err)
	case r.count == maxAggregateRejectsLogged+1:
		log.Printf("%s aggregate on column '%s': more than %d rows skipped for their where, stop reporting them",
			r.op, r.column, maxAggregateRejectsLogged)
	}
}

// whereMatches evaluates an aggregate column's where for one row. A row
// matches when there is no where, or when the where evaluates to true. A row
// for which the where cannot be evaluated does not match, and is reported.
func whereMatches(where evalExpression, input []any, skipped *aggregateRejects) bool {
	if where == nil {
		return true
	}
	w, err := where.Eval(input)
	if err != nil {
		skipped.skipRow(err)
		return false
	}
	return w != nil && w.(int) == 1
}

// TransformationColumnSpec Type count
type countColumnEval struct {
	inputPos     int
	outputPos    int
	where        evalExpression
	whereSkipped aggregateRejects
}

// Update: a count is 0 from the first row it reads, counted or not, so a group
// whose rows the where rejects, or whose column is null, counts 0, as SQL's count
// does and as distinct_count does. It was null until 2026-12-20. An aggregate
// that reads no row at all still writes a null count: a filter on a count IS
// NOT NULL is how a step drops the row an aggregate writes for a node that read
// nothing (configuration-traps.md, trap 5).
func (ctx *countColumnEval) Update(currentValue *[]any, input *[]any) error {
	if currentValue == nil || input == nil {
		return fmt.Errorf("error countColumnEval.update cannot have nil currentValue or input")
	}
	ctx.rowRead(currentValue)
	// if count(column_name), make sure the column is not nil
	if ctx.inputPos >= 0 && (*input)[ctx.inputPos] == nil {
		return nil
	}
	if !whereMatches(ctx.where, *input, &ctx.whereSkipped) {
		return nil
	}
	(*currentValue)[ctx.outputPos] = (*currentValue)[ctx.outputPos].(int64) + 1
	return nil
}

// rowRead: a row was read, so the count is 0 if it was not yet a number. A case
// calls it for a count in a branch the row did not take (rowReader).
func (ctx *countColumnEval) rowRead(currentValue *[]any) {
	if (*currentValue)[ctx.outputPos] == nil {
		(*currentValue)[ctx.outputPos] = int64(0)
	}
}
func (ctx *countColumnEval) Done(currentValue *[]any) error {
	return nil
}

func (ctx *BuilderContext) BuildCountTCEvaluator(source *InputChannel, outCh *OutputChannel,
	spec *TransformationColumnSpec) (TransformationColumnEvaluator, error) {

	if spec == nil || spec.Expr == nil {
		return nil, fmt.Errorf("error: Type count must have Expr != nil")
	}
	inputPos := -1
	var ok bool
	if *spec.Expr != "*" {
		inputPos, ok = (*source.Columns)[*spec.Expr]
		if !ok {
			return nil, fmt.Errorf("error: count needs a valid column name or * to count all rows")
		}
	}
	var where evalExpression
	var err error
	if spec.Where != nil {
		where, err = ctx.BuildExprNodeEvaluator(source.Name, *source.Columns, spec.Where)
		if err != nil {
			return nil, fmt.Errorf("while building where expression: %v", err)
		}
	}
	outputPos, ok := (*outCh.Columns)[spec.Name]
	if !ok {
		return nil, fmt.Errorf("error column %s not found in output source %s", spec.Name, outCh.Name)
	}
	return &countColumnEval{
		inputPos:     inputPos,
		outputPos:    outputPos,
		where:        where,
		whereSkipped: aggregateRejects{op: "count", column: spec.Name},
	}, nil
}

// TransformationColumnSpec Type distinct_count
type distinctCountColumnEval struct {
	inputPos     int
	outputPos    int
	where        evalExpression
	whereSkipped aggregateRejects
}

func (ctx *distinctCountColumnEval) Update(currentValue *[]any, input *[]any) error {
	if currentValue == nil || input == nil {
		return fmt.Errorf("error countColumnEval.update cannot have nil currentValue or input")
	}
	// if count(column_name), make sure the column is not nil
	value := (*input)[ctx.inputPos]
	if value == nil {
		return nil
	}
	if !whereMatches(ctx.where, *input, &ctx.whereSkipped) {
		return nil
	}
	var valuesTxt string
	switch vv := value.(type) {
	case string:
		valuesTxt = vv
	case int:
		valuesTxt = strconv.Itoa(vv)
	case int64:
		valuesTxt = strconv.FormatInt(vv, 10)
	case float64:
		valuesTxt = strconv.FormatFloat(vv, 'f', -1, 64)
	default:
		valuesTxt = fmt.Sprintf("%v", vv)
	}
	// The operator must be stateless, keep the distinct values in currentValue
	var distinctValues map[string]bool
	m := (*currentValue)[ctx.outputPos]
	if m == nil {
		distinctValues = make(map[string]bool)
		(*currentValue)[ctx.outputPos] = distinctValues
	} else {
		distinctValues = m.(map[string]bool)
	}
	distinctValues[valuesTxt] = true
	return nil
}
func (ctx *distinctCountColumnEval) Done(currentValue *[]any) error {
	if currentValue == nil {
		return nil
	}
	// A count already written is left as it is: a distinct_count in each branch
	// of a case may write the same column, and the case calls Done on both.
	switch m := (*currentValue)[ctx.outputPos].(type) {
	case nil:
		(*currentValue)[ctx.outputPos] = int64(0)
	case map[string]bool:
		(*currentValue)[ctx.outputPos] = int64(len(m))
	}
	return nil
}

func (ctx *BuilderContext) BuildDistinctCountTCEvaluator(source *InputChannel, outCh *OutputChannel,
	spec *TransformationColumnSpec) (TransformationColumnEvaluator, error) {

	if spec == nil || spec.Expr == nil {
		return nil, fmt.Errorf("error: Type distinct_count must have Expr != nil")
	}
	inputPos, ok := (*source.Columns)[*spec.Expr]
	if !ok {
		return nil, fmt.Errorf("error, count_distinct needs a valid column name")
	}
	var where evalExpression
	var err error
	if spec.Where != nil {
		where, err = ctx.BuildExprNodeEvaluator(source.Name, *source.Columns, spec.Where)
		if err != nil {
			return nil, fmt.Errorf("while building where expression: %v", err)
		}
	}
	outputPos, ok := (*outCh.Columns)[spec.Name]
	if !ok {
		return nil, fmt.Errorf("error column %s not found in output source %s", spec.Name, outCh.Name)
	}
	return &distinctCountColumnEval{
		inputPos:     inputPos,
		outputPos:    outputPos,
		where:        where,
		whereSkipped: aggregateRejects{op: "distinct_count", column: spec.Name},
	}, nil
}

// add function used for aggregates, supports int, int64, float64
func add(lhs any, rhs any, castFnc *CastToRdfFnc) (any, error) {
	var err error
	if rhs == nil {
		return lhs, nil
	}
	if lhs == nil {
		if castFnc != nil {
			lhs, err = castFnc.Cast(rhs)
		} else {
			lhs = rhs
		}
		return lhs, err
	}

	switch lhsv := lhs.(type) {
	case int:
		switch rhsv := rhs.(type) {
		case int:
			return lhsv + rhsv, nil
		case int64:
			return int64(lhsv) + rhsv, nil
		case float64:
			return float64(lhsv) + rhsv, nil
		case string:
			rhsvInt, err := strconv.Atoi(rhsv)
			return lhsv + rhsvInt, err
		}

	case int64:
		switch rhsv := rhs.(type) {
		case int:
			return lhsv + int64(rhsv), nil
		case int64:
			return lhsv + rhsv, nil
		case float64:
			return float64(lhsv) + rhsv, nil
		case string:
			rhsvInt, err := strconv.ParseInt(rhsv, 10, 64)
			return lhsv + rhsvInt, err
		}

	case float64:
		switch rhsv := rhs.(type) {
		case int:
			return lhsv + float64(rhsv), nil
		case int64:
			return lhsv + float64(rhsv), nil
		case float64:
			return lhsv + rhsv, nil
		case string:
			rhsvFloat, err := strconv.ParseFloat(rhsv, 64)
			return lhsv + rhsvFloat, err
		}
	}
	return nil, fmt.Errorf("add called with unsupported types: (%T, %T)", lhs, rhs)
}

// TransformationColumnSpec Type sum
type sumColumnEval struct {
	inputPos     int
	outputPos    int
	where        evalExpression
	whereSkipped aggregateRejects
	cast2RdfType *CastToRdfFnc
	rejects      aggregateRejects
}

func (ctx *sumColumnEval) Update(currentValue *[]any, input *[]any) error {
	if currentValue == nil || input == nil {
		return fmt.Errorf("error sumColumnEval.update cannot have nil currentValue or input")
	}
	// sum(column_name), make sure the column is not nil
	value := (*input)[ctx.inputPos]
	if value == nil {
		return nil
	}
	if !whereMatches(ctx.where, *input, &ctx.whereSkipped) {
		return nil
	}
	var err error
	cv := (*currentValue)[ctx.outputPos]
	cv, err = add(cv, value, ctx.cast2RdfType)
	if err != nil {
		// Ignore the value, keep the sum of the others
		ctx.rejects.reject(value, err)
		return nil
	}
	(*currentValue)[ctx.outputPos] = cv
	return nil
}
func (ctx *sumColumnEval) Done(currentValue *[]any) error {
	return nil
}

func (ctx *BuilderContext) BuildSumTCEvaluator(source *InputChannel, outCh *OutputChannel,
	spec *TransformationColumnSpec) (TransformationColumnEvaluator, error) {

	if spec == nil || spec.Expr == nil {
		return nil, fmt.Errorf("error: Type sum must have Expr != nil")
	}
	inputPos, ok := (*source.Columns)[*spec.Expr]
	if !ok {
		return nil, fmt.Errorf("error, sum needs a valid column name")
	}
	var where evalExpression
	var err error
	if spec.Where != nil {
		where, err = ctx.BuildExprNodeEvaluator(source.Name, *source.Columns, spec.Where)
		if err != nil {
			return nil, fmt.Errorf("while building where expression for sum aggregate: %v", err)
		}
	}
	outputPos, ok := (*outCh.Columns)[spec.Name]
	if !ok {
		return nil, fmt.Errorf("error column %s not found in output source %s", spec.Name, outCh.Name)
	}
	var cast2RdfType *CastToRdfFnc
	if spec.AsRdfType != "" {
		cast2RdfType = NewCastToRdfFnc("", spec.AsRdfType, new(false))
	}
	return &sumColumnEval{
		inputPos:     inputPos,
		outputPos:    outputPos,
		where:        where,
		whereSkipped: aggregateRejects{op: "sum", column: spec.Name},
		cast2RdfType: cast2RdfType,
		rejects:      aggregateRejects{op: "sum", column: spec.Name},
	}, nil
}

// min function used for aggregates, supports int, int64, float64, time
func minMaxAgg(lhs any, rhs any, castFnc *CastToRdfFnc, isMin bool) (any, error) {
	var err error
	if rhs == nil {
		return lhs, nil
	}
	if lhs == nil {
		if castFnc != nil {
			lhs, err = castFnc.Cast(rhs)
		} else {
			lhs = rhs
		}
		return lhs, err
	}
	switch lhsv := lhs.(type) {
	case string:
		switch rhsv := rhs.(type) {
		case string:
			if isMin {
				if lhsv < rhsv {
					return lhsv, nil
				}
				return rhsv, nil
			} else {
				if lhsv > rhsv {
					return lhsv, nil
				}
				return rhsv, nil
			}
		default:
			rhsvStr := fmt.Sprintf("%v", rhsv)
			if isMin {
				if lhsv < rhsvStr {
					return lhsv, nil
				}
				return rhsvStr, nil
			} else {
				if lhsv > rhsvStr {
					return lhsv, nil
				}
				return rhsvStr, nil
			}
		}
	case int:
		switch rhsv := rhs.(type) {
		case int:
			if isMin {
				return min(lhsv, rhsv), nil
			}
			return max(lhsv, rhsv), nil
		case int64:
			if isMin {
				return min(int64(lhsv), rhsv), nil
			}
			return max(int64(lhsv), rhsv), nil
		case float64:
			if isMin {
				return min(float64(lhsv), rhsv), nil
			}
			return max(float64(lhsv), rhsv), nil
		case string:
			rhsvInt, err := strconv.Atoi(rhsv)
			if isMin {
				return min(lhsv, rhsvInt), err
			}
			return max(lhsv, rhsvInt), err
		}

	case int64:
		switch rhsv := rhs.(type) {
		case int:
			if isMin {
				return min(lhsv, int64(rhsv)), nil
			}
			return max(lhsv, int64(rhsv)), nil
		case int64:
			if isMin {
				return min(lhsv, rhsv), nil
			}
			return max(lhsv, rhsv), nil
		case float64:
			if isMin {
				return min(float64(lhsv), rhsv), nil
			}
			return max(float64(lhsv), rhsv), nil
		case string:
			rhsvInt, err := strconv.ParseInt(rhsv, 10, 64)
			if isMin {
				return min(lhsv, rhsvInt), err
			}
			return max(lhsv, rhsvInt), err
		}

	case float64:
		switch rhsv := rhs.(type) {
		case int:
			if isMin {
				return min(lhsv, float64(rhsv)), nil
			}
			return max(lhsv, float64(rhsv)), nil
		case int64:
			if isMin {
				return min(lhsv, float64(rhsv)), nil
			}
			return max(lhsv, float64(rhsv)), nil
		case float64:
			if isMin {
				return min(lhsv, rhsv), nil
			}
			return max(lhsv, rhsv), nil
		case string:
			rhsvFloat, err := strconv.ParseFloat(rhsv, 64)
			if isMin {
				return min(lhsv, rhsvFloat), err
			}
			return max(lhsv, rhsvFloat), err
		}

	case time.Time:
		switch rhsv := rhs.(type) {
		case time.Time:
			if isMin {
				if lhsv.Before(rhsv) {
					return lhsv, nil
				}
				return rhsv, nil
			} else {
				if lhsv.After(rhsv) {
					return lhsv, nil
				}
				return rhsv, nil
			}
		case string:
			rhsvTime, err := ParseDate(rhsv)
			if err != nil {
				return nil, err
			}
			if isMin {
				if lhsv.Before(*rhsvTime) {
					return lhsv, nil
				}
				return *rhsvTime, nil
			} else {
				if lhsv.After(*rhsvTime) {
					return lhsv, nil
				}
				return *rhsvTime, nil
			}
		}
	}
	return nil, fmt.Errorf("minAgg called with unsupported types: (%T, %T)", lhs, rhs)
}

// TransformationColumnSpec Type min
type minMaxColumnEval struct {
	inputPos     int
	outputPos    int
	where        evalExpression
	whereSkipped aggregateRejects
	isMin        bool
	cast2RdfType *CastToRdfFnc
	rejects      aggregateRejects
}

func (ctx *minMaxColumnEval) Update(currentValue *[]any, input *[]any) error {
	if currentValue == nil || input == nil {
		return fmt.Errorf("error minColumnEval.update cannot have nil currentValue or input")
	}
	value := (*input)[ctx.inputPos]
	if value == nil {
		return nil
	}
	if !whereMatches(ctx.where, *input, &ctx.whereSkipped) {
		return nil
	}
	cv, err := minMaxAgg((*currentValue)[ctx.outputPos], value, ctx.cast2RdfType, ctx.isMin)
	if err != nil {
		// Ignore the value, keep the value held
		ctx.rejects.reject(value, err)
		return nil
	}
	(*currentValue)[ctx.outputPos] = cv
	return nil
}
func (ctx *minMaxColumnEval) Done(currentValue *[]any) error {
	return nil
}

func (ctx *BuilderContext) BuildMinMaxTCEvaluator(source *InputChannel, outCh *OutputChannel,
	spec *TransformationColumnSpec, isMin bool) (TransformationColumnEvaluator, error) {
	if spec == nil || spec.Expr == nil {
		if isMin {
			return nil, fmt.Errorf("error: Type min must have Expr != nil")
		} else {
			return nil, fmt.Errorf("error: Type max must have Expr != nil")
		}
	}
	inputPos, ok := (*source.Columns)[*spec.Expr]
	if !ok {
		return nil, fmt.Errorf("error, min/max needs a valid column name")
	}
	var where evalExpression
	var err error
	if spec.Where != nil {
		where, err = ctx.BuildExprNodeEvaluator(source.Name, *source.Columns, spec.Where)
		if err != nil {
			return nil, fmt.Errorf("while building where expression for min/max aggregate: %v", err)
		}
	}
	outputPos, ok := (*outCh.Columns)[spec.Name]
	if !ok {
		return nil, fmt.Errorf("error column %s not found in output source %s", spec.Name, outCh.Name)
	}
	var cast2RdfType *CastToRdfFnc
	if spec.AsRdfType != "" {
		cast2RdfType = NewCastToRdfFnc("", spec.AsRdfType, new(false))
	}
	op := "max"
	if isMin {
		op = "min"
	}
	return &minMaxColumnEval{
		inputPos:     inputPos,
		outputPos:    outputPos,
		where:        where,
		whereSkipped: aggregateRejects{op: op, column: spec.Name},
		isMin:        isMin,
		cast2RdfType: cast2RdfType,
		rejects:      aggregateRejects{op: op, column: spec.Name},
	}, nil
}

// TransformationColumnSpec Type avrg
type avrgColumnEval struct {
	inputPos     int
	outputPos    int
	where        evalExpression
	whereSkipped aggregateRejects
	nbrSamples   int64
	cast2RdfType *CastToRdfFnc
	rejects      aggregateRejects
}

func (ctx *avrgColumnEval) alphaFactor() float64 {
	if ctx.nbrSamples <= 1 {
		return 1.0
	}
	return 2.0 / (float64(ctx.nbrSamples) + 1.0)
}

func (ctx *avrgColumnEval) calcAvrg(lhs, rhs float64) float64 {
	alpha := ctx.alphaFactor()
	return alpha*rhs + (1.0-alpha)*lhs
}

// avrg function used for aggregates, supports int, int64, float64
func (ctx *avrgColumnEval) avrg(lhs any, rhs any, castFnc *CastToRdfFnc) (any, error) {
	var err error
	if rhs == nil {
		return lhs, nil
	}
	if lhs == nil {
		if castFnc != nil {
			lhs, err = castFnc.Cast(rhs)
		} else {
			lhs = rhs
		}
		return lhs, err
	}

	switch lhsv := lhs.(type) {

	case float64:
		switch rhsv := rhs.(type) {
		case float64:
			return ctx.calcAvrg(lhsv, rhsv), nil
		case string:
			rhsvFloat, err := strconv.ParseFloat(rhsv, 64)
			return ctx.calcAvrg(lhsv, rhsvFloat), err
		}
	}
	return nil, fmt.Errorf("avrg called with unsupported types: (%T, %T)", lhs, rhs)
}

func (ctx *avrgColumnEval) Update(currentValue *[]any, input *[]any) error {
	if currentValue == nil || input == nil {
		return fmt.Errorf("error avrgColumnEval.update cannot have nil currentValue or input")
	}
	// avrg(column_name), make sure the column is not nil
	value := (*input)[ctx.inputPos]
	if value == nil {
		return nil
	}
	if !whereMatches(ctx.where, *input, &ctx.whereSkipped) {
		return nil
	}
	var err error
	ctx.nbrSamples++
	cv := (*currentValue)[ctx.outputPos]
	cv, err = ctx.avrg(cv, value, ctx.cast2RdfType)
	if err != nil {
		// Ignore the value, it is not a sample
		ctx.nbrSamples--
		ctx.rejects.reject(value, err)
		return nil
	}
	(*currentValue)[ctx.outputPos] = cv
	return nil
}
func (ctx *avrgColumnEval) Done(currentValue *[]any) error {
	return nil
}

func (ctx *BuilderContext) BuildAvrgTCEvaluator(source *InputChannel, outCh *OutputChannel,
	spec *TransformationColumnSpec) (TransformationColumnEvaluator, error) {

	if spec == nil || spec.Expr == nil {
		return nil, fmt.Errorf("error: Type avrg must have Expr != nil")
	}
	inputPos, ok := (*source.Columns)[*spec.Expr]
	if !ok {
		return nil, fmt.Errorf("error, avrg needs a valid column name")
	}
	var where evalExpression
	var err error
	if spec.Where != nil {
		where, err = ctx.BuildExprNodeEvaluator(source.Name, *source.Columns, spec.Where)
		if err != nil {
			return nil, fmt.Errorf("while building where expression for avrg aggregate: %v", err)
		}
	}
	outputPos, ok := (*outCh.Columns)[spec.Name]
	if !ok {
		return nil, fmt.Errorf("error column %s not found in output source %s", spec.Name, outCh.Name)
	}
	var cast2RdfType *CastToRdfFnc
	if spec.AsRdfType != "" {
		cast2RdfType = NewCastToRdfFnc("", spec.AsRdfType, new(false))
	}
	return &avrgColumnEval{
		inputPos:     inputPos,
		outputPos:    outputPos,
		where:        where,
		whereSkipped: aggregateRejects{op: "avrg", column: spec.Name},
		cast2RdfType: cast2RdfType,
		rejects:      aggregateRejects{op: "avrg", column: spec.Name},
	}, nil
}
