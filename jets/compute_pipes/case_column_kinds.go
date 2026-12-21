package compute_pipes

import (
	"fmt"
	"strings"

	"github.com/artisoft-io/jetstore/jets/wsvalidate"
)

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
//
// **Two aggregates of one list writing one output column, of a pair not
// refused, are warned of when the workspace IDE saves the configuration**
// (aggregateColumnSharingFindings), and the start says nothing: they add into
// one value, so two counts count each row twice and a sum and a min give
// neither. Measured 2026-12-20, 116 configurations: one such column, the two
// identical counts above.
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
			// A case column's own writes are checkCaseKinds', above, which
			// refuses a pair of them: first.index is another column here.
			if !refusedKinds(first.kind, w.kind) {
				continue
			}
			counting := first.kind
			if !countingKind(counting) {
				counting = w.kind
			}
			return fmt.Errorf("%s[%d] and %s[%d] write column '%s' with a %s and with a %s: "+
				"a %s keeps its own kind of value in the column while the rows are read, so it "+
				"shares a column only with another %s",
				list, first.index, list, i, w.name, first.kind, w.kind, counting, counting)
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

// refusedKinds are two column kinds that may not write one output column, in a
// case's branches or side by side: a count or a distinct_count with any other
// kind.
func refusedKinds(a, b string) bool {
	return a != b && (countingKind(a) || countingKind(b))
}

// checkCaseKinds refuses a case column, nested cases included, whose branches
// write one output column with a count or a distinct_count and with a column of
// another kind. The error names the column and the two kinds. A branch's
// map_reduce writes what its apply_reduce writes, with the kinds of its
// apply_reduce's columns (columnWrites), so the builder of a case column
// (BuildCaseExprTCEvaluator) refuses a map_reduce reducing with a count beside a
// sum as the start does; until 2026-12-20 it read the map_reduce as writing its
// own name, and built it.
func checkCaseKinds(caseCol *TransformationColumnSpec) error {
	var leaves []*TransformationColumnSpec
	caseLeaves(caseCol, &leaves)
	kindOf := make(map[string]string, len(leaves))
	for _, leaf := range leaves {
		for _, w := range columnWrites(leaf) {
			kind, seen := kindOf[w.name]
			if !seen {
				kindOf[w.name] = w.kind
				continue
			}
			if !refusedKinds(kind, w.kind) {
				continue
			}
			counting := kind
			if !countingKind(counting) {
				counting = w.kind
			}
			return fmt.Errorf("the case column's branches write column '%s' with a %s and with a %s: "+
				"a %s keeps its own kind of value in the column while the rows are read, so across "+
				"the branches of a case it shares a column only with another %s",
				w.name, kind, w.kind, counting, counting)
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

// caseLeafWrites is the output columns a column writes that is neither a case
// nor a map_reduce (columnWrites reads through those): its name, or for a
// lookup the names of the values it writes.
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

// aggregateKind is a column kind that aggregates the rows it reads into its
// output column.
func aggregateKind(kind string) bool {
	switch kind {
	case "count", "distinct_count", "sum", "min", "max", "avrg":
		return true
	}
	return false
}

// aggregateColumnSharingFindings warns, when the workspace IDE saves a
// configuration (ValidateConfigDocument), of two aggregate columns of one list
// or more writing one output column, of kinds the start does not refuse
// (refusedKinds): two counts, two distinct_counts, or any two of sum, min, max
// and avrg. Each adds the rows it reads into the one value, so two counts count
// each row twice and a sum and a min give neither. The lists are those
// validateCaseColumnKinds reads: a transformation's columns, a
// conditional_config's then, a map_reduce's apply_map and apply_reduce, and
// here also each branch of a case, whose columns write on the same rows. The
// branches of one case are not one list: each writes on the rows it takes, so
// two sums in two branches are a sum over both. A pair of kinds that is
// refused is left to the refusal. A warning, not an error, and not checked at
// the start: a pipeline that runs today runs unchanged.
func aggregateColumnSharingFindings(cfg *ComputePipesConfig) []wsvalidate.Finding {
	var findings []wsvalidate.Finding
	for _, step := range configSteps(cfg) {
		for i := range step.pipes {
			for j := range step.pipes[i].Apply {
				spec := &step.pipes[i].Apply[j]
				path := fmt.Sprintf("%s/%d/apply/%d", step.path, i, j)
				aggregateSharingOf(columnPointers(spec.Columns), path+"/columns", "columns", &findings)
				for k, cond := range spec.ConditionalConfig {
					if cond == nil {
						continue
					}
					aggregateSharingOf(columnPointers(cond.Then.Columns),
						fmt.Sprintf("%s/conditional_config/%d/then/columns", path, k), "columns", &findings)
				}
			}
		}
	}
	return findings
}

func columnPointers(columns []TransformationColumnSpec) []*TransformationColumnSpec {
	ptrs := make([]*TransformationColumnSpec, len(columns))
	for i := range columns {
		ptrs[i] = &columns[i]
	}
	return ptrs
}

// aggregateSharingOf appends the findings of one list of columns, at JSON
// Pointer path and named list in the message, then those of the lists nested
// in its columns: a case's branches and a map_reduce's phases.
func aggregateSharingOf(columns []*TransformationColumnSpec, path, list string, findings *[]wsvalidate.Finding) {
	var names []string
	kindsOf := make(map[string][]string)
	writersOf := make(map[string][]int)
	for i, col := range columns {
		if col == nil {
			continue
		}
		for _, w := range columnWrites(col) {
			if _, seen := kindsOf[w.name]; !seen {
				names = append(names, w.name)
			}
			kindsOf[w.name] = append(kindsOf[w.name], w.kind)
			writers := writersOf[w.name]
			if !aggregateKind(w.kind) || (len(writers) > 0 && writers[len(writers)-1] == i) {
				// Not an aggregate, or a case column's second branch writing it.
				continue
			}
			writersOf[w.name] = append(writers, i)
		}
	}
	for _, name := range names {
		writers := writersOf[name]
		if len(writers) < 2 || anyRefusedKinds(kindsOf[name]) {
			continue
		}
		var cols, kinds []string
		same := true
		for _, i := range writers {
			cols = append(cols, fmt.Sprintf("%s[%d]", list, i))
			for _, w := range columnWrites(columns[i]) {
				if w.name == name && aggregateKind(w.kind) {
					kinds = append(kinds, "a "+w.kind)
					same = same && w.kind == strings.TrimPrefix(kinds[0], "a ")
					break
				}
			}
		}
		with := "with " + andList(kinds)
		if same {
			with = "each with " + kinds[0]
		}
		*findings = append(*findings, wsvalidate.Finding{
			Severity: wsvalidate.Warning,
			Code:     "cpipes_config_aggregate_shared_column",
			Message: fmt.Sprintf("%s write column '%s', %s: two aggregates of one list add into one value, "+
				"so two counts count each row twice and a sum and a min give neither; give each its own column",
				andList(cols), name, with),
			Path: fmt.Sprintf("%s/%d", path, writers[1]),
		})
	}
	for i, col := range columns {
		if col == nil {
			continue
		}
		colPath := fmt.Sprintf("%s/%d", path, i)
		colList := fmt.Sprintf("%s[%d]", list, i)
		switch col.Type {
		case "case":
			for k := range col.CaseExpr {
				aggregateSharingOf(col.CaseExpr[k].Then, fmt.Sprintf("%s/case_expr/%d/then", colPath, k),
					fmt.Sprintf("%s.case_expr[%d].then", colList, k), findings)
			}
			aggregateSharingOf(col.ElseExpr, colPath+"/else_expr", colList+".else_expr", findings)
		case "map_reduce":
			aggregateSharingOf(columnPointers(col.ApplyMap), colPath+"/apply_map", colList+".apply_map", findings)
			aggregateSharingOf(columnPointers(col.ApplyReduce), colPath+"/apply_reduce", colList+".apply_reduce", findings)
		}
	}
}

// anyRefusedKinds is whether two of kinds are refusedKinds.
func anyRefusedKinds(kinds []string) bool {
	for i := range kinds {
		for j := i + 1; j < len(kinds); j++ {
			if refusedKinds(kinds[i], kinds[j]) {
				return true
			}
		}
	}
	return false
}

// andList joins items as a sentence does: "a", "a and b", "a, b and c".
func andList(items []string) string {
	if len(items) <= 1 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}
