package compute_pipes

import "fmt"

// validateCaseColumnKinds refuses a case column whose branches write one output
// column with a count or a distinct_count and with a column of another kind.
//
// **A count and a distinct_count keep their own kind of value in the output
// column while the rows are read**: a count an int64 it adds one to
// (countColumnEval.Update, set to 0 for every row a case reads, rowRead), a
// distinct_count the set of the values it has seen, turned into their count at
// Done (distinctCountColumnEval). Each reads the column back as its own kind
// with a type assertion, so once a column of another kind has written there
// the next row the count or the distinct_count takes stops the pipeline with a
// panic: a count meeting a distinct_count's set, a distinct_count meeting a
// count's int64, a value's text, or the float64 of a sum, a min or a max.
// Two branches of a case are the place one output column is written by two
// columns, so they are where it happened.
//
// The other aggregates may share a column across a case's branches, with each
// other and with the columns that are not aggregates: sum, min, max and avrg
// read what the column holds through add, minMaxAgg and avrg, which return an
// error for a value they cannot combine, and the aggregate ignores that value
// and says so (aggregateRejects). And a count shares a column with a count,
// as a distinct_count does with a distinct_count (doneBranches).
//
// The start refuses it (ValidatePipeSpecConfig), the save with it
// (configDocumentChecks), and the builder of a case column too
// (BuildCaseExprTCEvaluator), for a configuration that reaches a node without
// either. Measured 2026-12-20: no case column of the corpus writes a count or a
// distinct_count, nor any other aggregate.
func validateCaseColumnKinds(cpConfig *ComputePipesConfig) error {
	for _, step := range allComputePipesSteps(cpConfig) {
		for i := range step {
			for j := range step[i].Apply {
				if err := checkCaseColumnKindsOf(&step[i].Apply[j]); err != nil {
					return err
				}
				for k, cond := range step[i].Apply[j].ConditionalConfig {
					if cond == nil {
						continue
					}
					if err := checkCaseColumnKindsOf(&cond.Then); err != nil {
						return fmt.Errorf("%v (conditional_config[%d])", err, k)
					}
				}
			}
		}
	}
	return nil
}

func checkCaseColumnKindsOf(spec *TransformationSpec) error {
	for i := range spec.Columns {
		if err := checkColumnCaseKinds(&spec.Columns[i]); err != nil {
			return fmt.Errorf("configuration error: the %s operator writing to channel '%s': %v",
				spec.Type, spec.OutputChannel.Name, err)
		}
	}
	return nil
}

// checkColumnCaseKinds checks the case columns of col: col itself when it is a
// case, and the cases in the phases of a map_reduce, which aggregate on their
// own.
func checkColumnCaseKinds(col *TransformationColumnSpec) error {
	if col == nil {
		return nil
	}
	switch col.Type {
	case "case":
		if err := checkCaseKinds(col); err != nil {
			return err
		}
		var leaves []*TransformationColumnSpec
		caseLeaves(col, &leaves)
		for _, leaf := range leaves {
			if leaf.Type == "map_reduce" {
				if err := checkColumnCaseKinds(leaf); err != nil {
					return err
				}
			}
		}
	case "map_reduce":
		for _, phase := range [][]TransformationColumnSpec{col.ApplyMap, col.ApplyReduce} {
			for i := range phase {
				if err := checkColumnCaseKinds(&phase[i]); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// countingKind is a column kind that keeps its own kind of value in the output
// column while the rows are read.
func countingKind(kind string) bool {
	return kind == "count" || kind == "distinct_count"
}

// checkCaseKinds refuses a case column, nested cases included, whose branches
// write one output column with a count or a distinct_count and with a column of
// another kind. The error names the column and the two kinds.
func checkCaseKinds(caseCol *TransformationColumnSpec) error {
	var leaves []*TransformationColumnSpec
	caseLeaves(caseCol, &leaves)
	kindOf := make(map[string]string, len(leaves))
	for _, leaf := range leaves {
		for _, name := range caseLeafWrites(leaf) {
			kind, seen := kindOf[name]
			if !seen {
				kindOf[name] = leaf.Type
				continue
			}
			if kind == leaf.Type || !(countingKind(kind) || countingKind(leaf.Type)) {
				continue
			}
			counting := kind
			if !countingKind(counting) {
				counting = leaf.Type
			}
			return fmt.Errorf("the case column's branches write column '%s' with a %s and with a %s: "+
				"a %s keeps its own kind of value in the column while the rows are read, so across "+
				"the branches of a case it shares a column only with another %s",
				name, kind, leaf.Type, counting, counting)
		}
	}
	return nil
}

// caseLeaves appends the columns of every branch of caseCol, then and else,
// reading through the case columns nested in them.
func caseLeaves(caseCol *TransformationColumnSpec, leaves *[]*TransformationColumnSpec) {
	add := func(col *TransformationColumnSpec) {
		switch {
		case col == nil:
		case col.Type == "case":
			caseLeaves(col, leaves)
		default:
			*leaves = append(*leaves, col)
		}
	}
	for i := range caseCol.CaseExpr {
		for _, col := range caseCol.CaseExpr[i].Then {
			add(col)
		}
	}
	for _, col := range caseCol.ElseExpr {
		add(col)
	}
}

// caseLeafWrites is the output columns a column of a case's branch writes: its
// name, or for a lookup the names of the values it writes.
func caseLeafWrites(col *TransformationColumnSpec) []string {
	if col.Type != "lookup" {
		return []string{col.Name}
	}
	names := make([]string, 0, len(col.LookupValues))
	for i := range col.LookupValues {
		names = append(names, col.LookupValues[i].Name)
	}
	return names
}
