package compute_pipes

import (
	"fmt"
	"strings"
)

// Operators counting the elements of a value, so a pipeline can count per array
// element what a report would count with unnest. A multi-valued column holds a
// []any once it is cast (CastToRdfType); a column with one value, or a
// multi-valued one cast with one element, holds that value alone. Both operators
// take either, so a column is counted the same whether it has one value or many.
//
// An element counts when it is present: not nil, and not a text that is empty
// once trimmed, which is how a cast reads a blank cell (castToRdfTypeFromTxt).
// A nil value has no element, and counts 0.
//
// Neither operator existed before, so no expression changes meaning: an unknown
// operator name is refused when the expression is built (BuildEvalOperator).

// countableElements returns the elements of v that are present.
func countableElements(v any) []any {
	var values []any
	switch vv := v.(type) {
	case nil:
		return nil
	case []any:
		values = vv
	case []string:
		values = stringsAsValues(vv)
	default:
		values = []any{vv}
	}
	present := make([]any, 0, len(values))
	for _, e := range values {
		if e == nil {
			continue
		}
		if s, ok := e.(string); ok && strings.TrimSpace(s) == "" {
			continue
		}
		present = append(present, e)
	}
	return present
}

// Operator COUNT_ELEMENTS -- unary operator: the number of elements of its
// argument that are present, as an int.
type opCountElements struct{}

func (op *opCountElements) Eval(lhs any, _ any) (any, error) {
	return len(countableElements(lhs)), nil
}

// Operator COUNT_MATCHING_REGEX -- binary operator: the number of elements of lhs
// that are present and match the regular expression rhs, as an int. The
// expression is Go's RE2 syntax, as for APPLY_REGEX (GetCompiledRegex), so it
// has no lookahead. An element is matched as its text: a text as it is, any
// other value as it is written to a csv file (encodeRdfTypeToTxt). The pattern
// is read on every call, so it may come from a column; the last pattern
// compiled is kept as APPLY_REGEX keeps it (lastRegex), and others are cached by
// GetCompiledRegex.
//
// A nil pattern gives nil, not 0: with no pattern nothing was checked. A pattern
// that is not a text, or does not compile, is an error, so the expression
// node's default applies.
type opCountMatchingRegex struct {
	last lastRegex
}

func (op *opCountMatchingRegex) Eval(lhs any, rhs any) (any, error) {
	if rhs == nil {
		return nil, nil
	}
	pattern, ok := rhs.(string)
	if !ok {
		return nil, fmt.Errorf("error: count_matching_regex rhs argument must be a regular expression as a string, got %T", rhs)
	}
	re, err := op.last.compiled(pattern)
	if err != nil {
		return nil, err
	}
	count := 0
	for _, e := range countableElements(lhs) {
		text, ok := e.(string)
		if !ok {
			text = encodeRdfTypeToTxt(e)
		}
		if re.MatchString(text) {
			count++
		}
	}
	return count, nil
}
