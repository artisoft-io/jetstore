package compute_pipes

import "fmt"

// TransformationColumnSpec Type case
type caseExprEvaluator struct {
	caseExpr []caseExprClause
	elseExpr []TransformationColumnEvaluator
}
type caseExprClause struct {
	whenCase  evalExpression
	thenCases []TransformationColumnEvaluator
}

// columnExpression indicate which column by position
// is to be updated by the evalExpression
type columnExpression struct {
	outputPos int
	evalExpr  evalExpression
}

func (ctx *caseExprEvaluator) Update(currentValue *[]any, input *[]any) error {
	if currentValue == nil || input == nil {
		return fmt.Errorf("error caseExprEvaluator.update cannot have nil currentValue or input")
	}
	if ctx.caseExpr == nil {
		return fmt.Errorf("error caseExprEvaluator.update cannot have nil caseExpr")
	}
	ctx.rowRead(currentValue)
	for i := range ctx.caseExpr {
		when, err := ctx.caseExpr[i].whenCase.Eval(*input)
		if err != nil {
			return fmt.Errorf("while evaluating case_expr when clause #%d: %v", i, err)
		}
		if ToBool(when) {
			for _, node := range ctx.caseExpr[i].thenCases {
				err := node.Update(currentValue, input)
				if err != nil {
					return fmt.Errorf("while evaluating case_expr then clause #%d: %v", i, err)
				}
			}
			return nil
		}
	}
	// No match apply default if provided
	for _, node := range ctx.elseExpr {
		err := node.Update(currentValue, input)
		if err != nil {
			return fmt.Errorf("while evaluating case_expr else clause: %v", err)
		}
	}
	return nil
}

// Done calls Done on the evaluators of every branch: doneBranches, after the
// builder, says why.
func (ctx *caseExprEvaluator) Done(currentValue *[]any) error { return ctx.doneBranches(currentValue) }
func (ctx *BuilderContext) BuildCaseExprTCEvaluator(source *InputChannel, outCh *OutputChannel,
	spec *TransformationColumnSpec) (TransformationColumnEvaluator, error) {

	if spec == nil || spec.CaseExpr == nil {
		return nil, fmt.Errorf("error: Type case_expr must have CaseExpr != nil")
	}

	caseExpr := make([]caseExprClause, len(spec.CaseExpr))
	for i := range spec.CaseExpr {
		whenCase, err := ctx.BuildExprNodeEvaluator(source.Name, *source.Columns, &spec.CaseExpr[i].When)
		if err != nil {
			return nil, fmt.Errorf("while building when clause for item %d: %v", i, err)
		}
		thenCases := make([]TransformationColumnEvaluator, len(spec.CaseExpr[i].Then))
		for i, tcSpec := range spec.CaseExpr[i].Then {
			expr, err := ctx.BuildTransformationColumnEvaluator(source, outCh, tcSpec)
			if err != nil {
				return nil, fmt.Errorf("while building then clause for item %d: %v", i, err)
			}
			thenCases[i] = expr
		}
		caseExpr[i] = caseExprClause{
			whenCase:  whenCase,
			thenCases: thenCases,
		}
	}

	elseExpr := make([]TransformationColumnEvaluator, len(spec.ElseExpr))
	for i, tcSpec := range spec.ElseExpr {
		expr, err := ctx.BuildTransformationColumnEvaluator(source, outCh, tcSpec)
		if err != nil {
			return nil, fmt.Errorf("while building else clause for case_expr: %v", err)
		}
		elseExpr[i] = expr
	}
	// Refused at the start too (validateCaseColumnKinds): this is for a
	// configuration that reaches the builder without passing there.
	if err := checkCaseKinds(spec); err != nil {
		return nil, fmt.Errorf("configuration error: %v", err)
	}
	return &caseExprEvaluator{
		caseExpr: caseExpr,
		elseExpr: elseExpr,
	}, nil
}

// rowReader is a column evaluator whose output depends on having read a row,
// whether the row is counted or not: a count is 0 once its aggregate has read a
// row (countColumnEval.Update). A case reads every row its aggregate reads and
// passes each one to one branch at most, so it tells the evaluators of every
// branch that a row was read: a count in a branch no row took is then 0, as a
// count whose where rejects every row is, and not null. A case that read no row
// tells nothing, so a count in it is null, as a count that read no row is.
type rowReader interface {
	rowRead(currentValue *[]any)
}

// rowRead: a case is a rowReader for the case columns nested in its branches.
func (ctx *caseExprEvaluator) rowRead(currentValue *[]any) {
	for i := range ctx.caseExpr {
		for _, node := range ctx.caseExpr[i].thenCases {
			if r, ok := node.(rowReader); ok {
				r.rowRead(currentValue)
			}
		}
	}
	for _, node := range ctx.elseExpr {
		if r, ok := node.(rowReader); ok {
			r.rowRead(currentValue)
		}
	}
}

// doneBranches calls Done on the evaluators of every branch, taken or not, as an
// aggregate does on its own columns (AggregateTransformationPipe.Done): an
// aggregate in a branch writes its value there, as a distinct_count turns the
// values it holds into their count. Two branches may write the same column, so
// each Done must leave a value it has already written as it is.
func (ctx *caseExprEvaluator) doneBranches(currentValue *[]any) error {
	for i := range ctx.caseExpr {
		for _, node := range ctx.caseExpr[i].thenCases {
			if err := node.Done(currentValue); err != nil {
				return fmt.Errorf("while calling done on case_expr then clause #%d: %v", i, err)
			}
		}
	}
	for _, node := range ctx.elseExpr {
		if err := node.Done(currentValue); err != nil {
			return fmt.Errorf("while calling done on case_expr else clause: %v", err)
		}
	}
	return nil
}
