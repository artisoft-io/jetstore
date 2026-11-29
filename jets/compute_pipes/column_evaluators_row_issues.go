package compute_pipes

import (
	"fmt"
	"sort"
	"strings"
)

// Row issues: something wrong with one record that a column evaluator reads past
// rather than refuses. The one row issue today is a record too short to have a key
// column, which the hash and map_reduce column evaluators read as a null there,
// since 2026-11-29, every path of their keys alike: the hash operator's expr,
// composite_expr, alternate_composite_expr and domain keys, and map_reduce's
// map_on and alternate_map_on. The record is evaluated with the null and goes on.
//
// The issue is reported when the operator has an error channel: as a row error
// naming the column and the record's length. Such an operator gives its column
// evaluators a rowIssueSink once they are built (reportRowIssuesTo); map_record
// does, writing the issue as it writes a column evaluator's error, under the same
// max_error_count, but without applying its on_error policy, since the record was
// not refused. An evaluator given no sink reports nothing: the record goes on with
// the null, and nothing is written.
//
// Until 2026-11-29 the hash operator's expr stopped the step on such a record, and
// map_reduce's map_on panicked, while the other key paths read the column as a
// null and said nothing.

// rowIssueSink receives a row issue: the input column it is about, and its message.
type rowIssueSink func(inputColumn, message string)

// rowIssueReporter is a column evaluator that may find a row issue, or that holds
// evaluators that may.
type rowIssueReporter interface {
	setRowIssueSink(sink rowIssueSink)
}

// reportRowIssuesTo gives ce the sink its row issues are reported to. An evaluator
// that finds none is left as it is.
func reportRowIssuesTo(ce TransformationColumnEvaluator, sink rowIssueSink) {
	if r, ok := ce.(rowIssueReporter); ok {
		r.setRowIssueSink(sink)
	}
}

// A case column holds evaluators, in its then and else clauses, that may find a
// row issue.
func (ctx *caseExprEvaluator) setRowIssueSink(sink rowIssueSink) {
	for i := range ctx.caseExpr {
		for _, ce := range ctx.caseExpr[i].thenCases {
			reportRowIssuesTo(ce, sink)
		}
	}
	for _, ce := range ctx.elseExpr {
		reportRowIssuesTo(ce, sink)
	}
}

// keyColumn is a column a key reads, by name and position.
type keyColumn struct {
	name string
	pos  int
}

func (c keyColumn) String() string {
	return fmt.Sprintf("%s (position %d)", c.name, c.pos)
}

// keyColumnNameAt is the name of the column at pos: the first in order, when several
// names share the position.
func keyColumnNameAt(columns *map[string]int, pos int) string {
	var names []string
	if columns != nil {
		for name, p := range *columns {
			if p == pos {
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		return fmt.Sprintf("#%d", pos)
	}
	sort.Strings(names)
	return names[0]
}

// keyColumnsOf is the column each key part reads, the parts as
// ParsePreprocessingExpressions makes them.
func keyColumnsOf(parts []PreprocessingFunction, columns *map[string]int) []keyColumn {
	out := make([]keyColumn, 0, len(parts))
	for _, pf := range parts {
		var pos int
		switch v := pf.(type) {
		case *DefaultPF:
			pos = v.inputPos
		case *FormatDatePF:
			pos = v.inputPos
		case *RemoveMiPF:
			pos = v.inputPos
		default:
			continue
		}
		out = append(out, keyColumn{name: keyColumnNameAt(columns, pos), pos: pos})
	}
	return out
}

// missingKeyColumns appends to missing the columns of cols that record is too
// short to have, each once.
func missingKeyColumns(record []any, cols []keyColumn, missing []keyColumn) []keyColumn {
	for _, c := range cols {
		if c.pos < len(record) {
			continue
		}
		seen := false
		for _, m := range missing {
			if m.pos == c.pos {
				seen = true
				break
			}
		}
		if !seen {
			missing = append(missing, c)
		}
	}
	return missing
}

// reportShortRecord reports, to sink, a record too short to have the key columns
// in missing. Nothing is reported without a sink, or with no column missing.
func reportShortRecord(sink rowIssueSink, evaluator string, record []any, missing []keyColumn) {
	if sink == nil || len(missing) == 0 {
		return
	}
	names := make([]string, len(missing))
	parts := make([]string, len(missing))
	for i, c := range missing {
		names[i] = c.name
		parts[i] = c.String()
	}
	noun := "column"
	if len(missing) > 1 {
		noun = "columns"
	}
	sink(strings.Join(names, ", "), fmt.Sprintf(
		"%s: no key %s %s in a record of length %d; read as null",
		evaluator, noun, strings.Join(parts, ", "), len(record)))
}
