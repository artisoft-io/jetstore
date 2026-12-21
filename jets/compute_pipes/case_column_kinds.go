package compute_pipes

import "fmt"

// validateCaseColumnKinds refuses a case column whose branches write one output
// column with a count or a distinct_count and with a column of another kind,
// and two columns of one list that do.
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
//
// **Two columns of one list writing one output column are refused on the same
// terms** (checkColumnListKinds): a count and a sum both named n write the
// column on every row, where a case's branches write it on the rows each takes,
// so a row stops the pipeline as it did across a case. A transformation's
// columns are a list, and so are a map_reduce's apply_map and its apply_reduce;
// a case column writes what its branches write, and a map_reduce what its
// apply_reduce writes. The other pairs are not refused, as in a case: a later
// column writes over an earlier one (a lookup only on a match), and a
// map_record that keeps its input row (no new_record) reads its own writes, so
// several maps of one column apply their cleansing functions in turn. Measured
// 2026-12-20, 116 configurations: 9 output columns are written by two columns
// of one list, 8 by maps chained that way and 1 by two identical counts, which
// count each row twice; none by a refused pair. The start and the save refuse
// such a pair; no builder does, as an operator's builder builds its columns one
// at a time.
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
	if err := checkColumnListKinds(spec.Columns, "columns"); err != nil {
		return fmt.Errorf("configuration error: the %s operator writing to channel '%s': %v",
			spec.Type, spec.OutputChannel.Name, err)
	}
	return nil
}

// checkColumnListKinds checks the columns of one list, a transformation's
// columns or a map_reduce's apply_map or apply_reduce: the case columns of each
// (checkColumnCaseKinds), then the output columns that two of them write, on
// the terms of a case's branches (checkCaseKinds). list names the list in the
// error.
func checkColumnListKinds(columns []TransformationColumnSpec, list string) error {
	for i := range columns {
		if err := checkColumnCaseKinds(&columns[i]); err != nil {
			return err
		}
	}
	type writer struct {
		index int
		kind  string
	}
	writerOf := make(map[string]writer)
	for i := range columns {
		for _, w := range columnWrites(&columns[i]) {
			first, seen := writerOf[w.name]
			if !seen {
				writerOf[w.name] = writer{i, w.kind}
				continue
			}
			if first.kind == w.kind || !(countingKind(first.kind) || countingKind(w.kind)) {
				continue
			}
			counting := first.kind
			if !countingKind(counting) {
				counting = w.kind
			}
			writers := fmt.Sprintf("%s[%d] and %s[%d] write", list, first.index, list, i)
			if first.index == i {
				// A case column whose branches checkCaseKinds reads as
				// writing other columns: a map_reduce writes its apply_reduce's.
				writers = fmt.Sprintf("%s[%d] writes", list, i)
			}
			return fmt.Errorf("%s column '%s' with a %s and with a %s: "+
				"a %s keeps its own kind of value in the column while the rows are read, so it "+
				"shares a column only with another %s",
				writers, w.name, first.kind, w.kind, counting, counting)
		}
	}
	return nil
}

// columnWrite is an output column a column writes, and the kind of the column
// that writes it.
type columnWrite struct {
	name, kind string
}

// columnWrites is the output columns col writes: a case column's are those of
// its branches, a map_reduce's those of its apply_reduce, a lookup's the names
// of its values, and any other column's its name.
func columnWrites(col *TransformationColumnSpec) []columnWrite {
	switch col.Type {
	case "case":
		var leaves []*TransformationColumnSpec
		caseLeaves(col, &leaves)
		var writes []columnWrite
		for _, leaf := range leaves {
			writes = append(writes, columnWrites(leaf)...)
		}
		return writes
	case "map_reduce":
		var writes []columnWrite
		for i := range col.ApplyReduce {
			writes = append(writes, columnWrites(&col.ApplyReduce[i])...)
		}
		return writes
	}
	names := caseLeafWrites(col)
	writes := make([]columnWrite, 0, len(names))
	for _, name := range names {
		writes = append(writes, columnWrite{name, col.Type})
	}
	return writes
}

// checkColumnCaseKinds checks the case columns of col: col itself when it is a
// case, and the phases of a map_reduce, which aggregate on their own
// (checkColumnListKinds).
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
		if err := checkColumnListKinds(col.ApplyMap, "map_reduce '"+col.Name+"' apply_map"); err != nil {
			return err
		}
		if err := checkColumnListKinds(col.ApplyReduce, "map_reduce '"+col.Name+"' apply_reduce"); err != nil {
			return err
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
