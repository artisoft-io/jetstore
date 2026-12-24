package compute_pipes

import (
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/artisoft-io/jetstore/jets/date_utils"
	"github.com/artisoft-io/jetstore/jets/jetrules/rdf"
	"github.com/google/uuid"
)

// Operator distance_months() -- binary operator that calculates the distance in months between two dates.
// semantics: (from_date distance_months to_date) returns the number of months between from_date and to_date.
// May return negative value if from_date is after to_date. If either argument is null, returns null.
// Accept string or date or int (seconds since epoch) as arguments. If string, will attempt to parse as date, if fails, will return error.
type opDMonths struct{}

func (op *opDMonths) Eval(lhs any, rhs any) (any, error) {
	if lhs == nil || rhs == nil {
		return nil, nil
	}
	var lhsDate, rhsDate time.Time

	switch lhsv := lhs.(type) {
	case string:
		// convert to date if possible
		lhsv = strings.Trim(lhsv, "\"")
		d, err := rdf.ParseDate(lhsv)
		if err != nil {
			return nil, fmt.Errorf("opDMonths lhs string, string not a date: %v", err)
		}
		lhsDate = *d
	case time.Time:
		lhsDate = lhsv
	case int:
		lhsDate = time.Unix(int64(lhsv), 0)
	default:
		return nil, fmt.Errorf("opDMonths incompatible types for lhs: '%T', rejected", lhs)
	}

	switch rhsv := rhs.(type) {
	case string:
		// convert to date if possible
		rhsv = strings.Trim(rhsv, "\"")
		d, err := rdf.ParseDate(rhsv)
		if err != nil {
			return nil, fmt.Errorf("opDMonths rhs string, string not a date: %v", err)
		}
		rhsDate = *d
	case time.Time:
		rhsDate = rhsv
	case int:
		rhsDate = time.Unix(int64(rhsv), 0)
	default:
		return nil, fmt.Errorf("opDMonths incompatible types for rhs: '%T', rejected", rhs)
	}

	v := (rhsDate.Year()-lhsDate.Year())*12 + int(rhsDate.Month()) - int(lhsDate.Month())
	return v, nil
}

type opApplyFormat struct{}

func (op *opApplyFormat) Eval(lhs any, rhs any) (any, error) {
	if lhs == nil || rhs == nil {
		return nil, nil
	}
	switch lhsv := lhs.(type) {
	case time.Time:
		switch rhsv := rhs.(type) {
		case string:
			switch strings.Count(rhsv, "%") {
			case 0:
				// Convert java date format if used
				writeFormat := date_utils.FromJavaDateFormat(rhsv, false)
				return lhsv.Format(writeFormat), nil
			case 3:
				return fmt.Sprintf(rhsv, lhsv.Year(), int(lhsv.Month()), lhsv.Day()), nil
			default:
				return fmt.Sprintf(rhsv, lhsv.Year(), int(lhsv.Month()), lhsv.Day(),
					lhsv.Hour(), lhsv.Minute(), lhsv.Second(), lhsv.Nanosecond()), nil
			}
		default:
			return nil, fmt.Errorf("error: apply_format rhs argument must be a format string")
		}
	default:
		switch rhsv := rhs.(type) {
		case string:
			return fmt.Sprintf(rhsv, lhsv), nil
		default:
			return nil, fmt.Errorf("error: apply_format rhs argument must be a format string")
		}
	}
}

// Operator APPLY_REGEX -- binary operator: the leftmost match of the regular
// expression rhs in the text lhs, or nil when there is none. The pattern is read
// on every call, so it may come from a column and differ from row to row. The
// last pattern compiled is kept (lastRegex), so a constant pattern is compiled
// once and compared, not looked up, on later rows; a pattern that differs is
// taken from GetCompiledRegex.
type opApplyRegex struct {
	last lastRegex
}

// lastRegex keeps the last pattern an operator compiled, so an operator whose
// pattern is a constant compiles it once and keeps it whatever GetCompiledRegex
// drops. It is atomic because an evaluator may be shared by goroutines.
type lastRegex struct {
	atomic.Pointer[regexp.Regexp]
}

// compiled returns pattern compiled, from the last pattern kept or from
// GetCompiledRegex.
func (l *lastRegex) compiled(pattern string) (*regexp.Regexp, error) {
	re := l.Load()
	if re != nil && re.String() == pattern {
		return re, nil
	}
	re, err := GetCompiledRegex(pattern)
	if err != nil {
		return nil, err
	}
	l.Store(re)
	return re, nil
}

// regexCacheGeneration bounds the patterns GetCompiledRegex keeps: at most two
// generations of this many, the current one and the one before it. A pattern
// found in the generation before is moved to the current one, so a pattern in
// use stays, and when the current generation is full the one before it is
// dropped: a pattern not used for a whole generation is compiled again when it
// is next read. Without a bound a pattern read from a column, which may differ
// on every row, would keep every value of the column for the life of the
// process. The corpus held 3 distinct patterns per workspace on 2026-12-20, so
// a constant pattern is never dropped in practice; one from a column is, and is
// then compiled again, which costs time and changes no result.
const regexCacheGeneration = 512

// regexEntry is a pattern compiled, or the error compiling it gave, so that an
// invalid pattern read on every row is compiled and logged once, not per row.
type regexEntry struct {
	re  *regexp.Regexp
	err error
}

type regexCacheT struct {
	mu       sync.Mutex
	current  map[string]regexEntry
	previous map[string]regexEntry
}

var regexCache = &regexCacheT{current: make(map[string]regexEntry)}

func (c *regexCacheT) load(pattern string) (regexEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.current[pattern]; ok {
		return e, true
	}
	if e, ok := c.previous[pattern]; ok {
		c.store(pattern, e)
		return e, true
	}
	return regexEntry{}, false
}

// store: c.mu is held.
func (c *regexCacheT) store(pattern string, e regexEntry) {
	if len(c.current) >= regexCacheGeneration {
		c.previous = c.current
		c.current = make(map[string]regexEntry, regexCacheGeneration)
	}
	c.current[pattern] = e
}

// storeIfAbsent stores e unless another goroutine stored pattern first, and
// returns the entry kept and whether it is e.
func (c *regexCacheT) storeIfAbsent(pattern string, e regexEntry) (regexEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kept, ok := c.current[pattern]; ok {
		return kept, false
	}
	c.store(pattern, e)
	return e, true
}

// size is the number of patterns the cache holds, for the tests.
func (c *regexCacheT) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.current) + len(c.previous)
}

// GetCompiledRegex returns pattern compiled, from a cache bounded by
// regexCacheGeneration. A pattern that does not compile is an error, and the
// error is kept as a compiled pattern is, so it is logged once, when it enters
// the cache. A pattern that compiles is not logged: it may come from a column.
func GetCompiledRegex(pattern string) (*regexp.Regexp, error) {
	e, ok := regexCache.load(pattern)
	if !ok {
		re, err := regexp.Compile(pattern)
		if err != nil {
			err = fmt.Errorf("while compiling regex '%s': %v", pattern, err)
		}
		var stored bool
		e, stored = regexCache.storeIfAbsent(pattern, regexEntry{re: re, err: err})
		if stored && err != nil {
			log.Println(err)
		}
	}
	return e.re, e.err
}

func (op *opApplyRegex) Eval(lhs any, rhs any) (any, error) {
	if lhs == nil || rhs == nil {
		return nil, nil
	}
	switch lhsv := lhs.(type) {
	case string:
		switch rhsv := rhs.(type) {
		case string:
			re, err := op.last.compiled(rhsv)
			if err != nil {
				return nil, err
			}
			// log.Println("apply regex on:", lhsv)
			vv := re.FindString(lhsv)
			if len(vv) == 0 {
				return nil, nil
			} else {
				return vv, nil
			}
		default:
			return nil, fmt.Errorf("error: apply_regex rhs argument must be a regular expression as a string")
		}
	default:
		return nil, fmt.Errorf("error: apply_regex lhs argument must be a string")
	}
}

type opFindAndReplace struct {
}

// opFindAndReplace implements a find and replace operator that replaces all occurrences of a substring with another substring.
// The lhs argumwent is the input string, the rhs is expected to be []any with 2 elements: the first element is the substring to find,
// the second element is the substring to replace with.
func (op *opFindAndReplace) Eval(lhs any, rhs any) (any, error) {
	if lhs == nil || rhs == nil {
		return nil, nil
	}
	rhsArr, ok := rhs.([]any)
	if !ok || len(rhsArr) != 2 {
		return nil, fmt.Errorf("error: find_and_replace rhs argument must be an array of 2 elements: [find, replace]")
	}
	find, ok1 := rhsArr[0].(string)
	replace, ok2 := rhsArr[1].(string)
	if !ok1 || !ok2 {
		return nil, fmt.Errorf("error: find_and_replace rhs argument must be an array of 2 strings: [find, replace]")
	}
	value, ok := lhs.(string)
	if !ok {
		return nil, fmt.Errorf("error: find_and_replace lhs argument must be a string got %T", lhs)
	}
	return strings.ReplaceAll(value, find, replace), nil
}

type opToArray struct {
}

// opToArray is a binary operator that retuns []any being the slice of lhs with rhs.
// This can be approximate as []any{lha, rhs}, however is lhs and/or rhs are themselves []any, we want to flatten them into a single array.
// For example, if lhs is []any{1, 2} and rhs is 3, we want to return []any{1, 2, 3}.
func (op *opToArray) Eval(lhs any, rhs any) (any, error) {
	if lhs == nil || rhs == nil {
		return nil, nil
	}
	var result []any
	switch lhsv := lhs.(type) {
	case []any:
		result = lhsv
	default:
		result = append(result, lhsv)
	}
	switch rhsv := rhs.(type) {
	case []any:
		result = append(result, rhsv...)
	default:
		result = append(result, rhsv)
	}
	return result, nil
}

// Operator length() -- unary operator: the length of a text, in bytes, or the
// number of elements of an array, every element counted, null and blank ones
// included (COUNT_ELEMENTS counts only the elements present). A null value has
// length 0. Any other type is refused.
type opLength struct{}

func (op *opLength) Eval(lhs any, _ any) (any, error) {
	if lhs == nil {
		return 0, nil
	}
	switch lhsv := lhs.(type) {
	case string:
		return len(lhsv), nil
	case []any:
		return len(lhsv), nil
	case []string:
		return len(lhsv), nil
	}
	return nil, fmt.Errorf("opLength expecting string or array argument, got %T, rejected", lhs)
}

// Operator NEW_UUID -- unary operator
type opNewUUID struct{}

func (op *opNewUUID) Eval(_ any, _ any) (any, error) {
	return uuid.NewString(), nil
}

// Operator IN
type opIn struct {
	noCase bool
}

func (op *opIn) Eval(lhs any, rhs any) (any, error) {
	values, ok := rhs.(map[any]bool)
	if !ok {
		return 0, fmt.Errorf("error: operator IN / IN_NO_CASE is expecting static_list as rhs argument")
	}
	if op.noCase {
		switch lhsv := lhs.(type) {
		case string:
			lhs = strings.ToUpper(lhsv)
		}
	}
	v := 0
	if values[lhs] {
		v = 1
	}
	return v, nil
}

// Operator CONTAINS / CONTAINS_NO_CASE -- binary operator, true when lhs contains rhs as a substring.
// The semantics are copied from the Go rules engine's ContainsOp
// (expr_operator_str_contains.go, at the go-engine-final tag) rather than re-derived, so that a workspace
// author who knows contains from a .jr file finds the same operator in a .pc.json: 1 when lhs
// contains rhs, 0 when it does not, and nil when either operand is not a string -- a nil operand
// included. Returning nil rather than an error for a non-string operand reads oddly in isolation and
// is deliberate; note that it also means the expression node's default does not fire, since that is
// reached on an error (eval_expression.go, expressionNodeEvaluator.Eval). A nil is false to ToBool,
// so a when clause of a case_expr does not take the branch.
// noCase upper-cases both sides here, in Eval, and that is deliberately not what opIn does: opIn's
// case-insensitivity is split, upper-casing the lhs in Eval and relying on the builder having
// upper-cased its static_list already (the IN_NO_CASE branch of BuildExprNodeEvaluator in
// eval_expression.go). A contains rhs is an ordinary expression rather than a static list, so nothing
// normalises it at build time and both sides have to be done here.
type opContains struct {
	noCase bool
}

func (op *opContains) Eval(lhs any, rhs any) (any, error) {
	if lhs == nil || rhs == nil {
		return nil, nil
	}
	lhsv, ok := lhs.(string)
	if !ok {
		return nil, nil
	}
	rhsv, ok := rhs.(string)
	if !ok {
		return nil, nil
	}
	if op.noCase {
		lhsv = strings.ToUpper(lhsv)
		rhsv = strings.ToUpper(rhsv)
	}
	if strings.Contains(lhsv, rhsv) {
		return 1, nil
	}
	return 0, nil
}
