package compute_pipes

import (
	"fmt"
	"strconv"
	"testing"
	"time"
)

// The comparison operators over every pair of the types an expression can
// hold: opLT, opLE, opGT and opGE (opGT and opGE call opLT and opLE with their
// sides swapped), then opEqual and opNotEqual.
//
// Until the fix that came with this file, opLT's and opLE's arm for a float64
// on the left and a string on the right compared the right side to the left,
// so that `textcol > 1.5` answered `textcol < 1.5`. The tests below compare
// every supported pair against the numbers the two sides stand for.

// compareKind names the Go type a side of a comparison holds.
type compareKind string

const (
	kString  compareKind = "string"
	kInt     compareKind = "int"
	kUint    compareKind = "uint"
	kInt64   compareKind = "int64"
	kUint64  compareKind = "uint64"
	kFloat64 compareKind = "float64"
)

var numericCompareKinds = []compareKind{kString, kInt, kUint, kInt64, kUint64, kFloat64}

// asCompareKind returns the number n as a value of kind k.
func asCompareKind(k compareKind, n int) any {
	switch k {
	case kString:
		return strconv.Itoa(n)
	case kInt:
		return n
	case kUint:
		return uint(n)
	case kInt64:
		return int64(n)
	case kUint64:
		return uint64(n)
	case kFloat64:
		return float64(n)
	}
	panic("unknown kind " + string(k))
}

// orderedPairs are the pairs of kinds opLT and opLE accept, and equalityPairs
// the pairs opEqual accepts: every pair of the six, either way round. Until
// the sides were read by readCmpSides (eval_operators_compare.go), a float64 or
// a uint or uint64 on the left refused some of them, and a pair a refused one
// way round was accepted the other way.
var orderedPairs = everyNumericPair()

var equalityPairs = orderedPairs

func everyNumericPair() map[compareKind]map[compareKind]bool {
	pairs := map[compareKind]map[compareKind]bool{}
	for _, lk := range numericCompareKinds {
		pairs[lk] = map[compareKind]bool{}
		for _, rk := range numericCompareKinds {
			pairs[lk][rk] = true
		}
	}
	return pairs
}

// comparePoints are the pairs of numbers each pair of kinds is compared at:
// less, greater and equal. They are positive and of one digit, so that a
// string compares as text in the order it compares as a number.
var comparePoints = [][2]int{{2, 7}, {7, 2}, {5, 5}}

func boolAsResult(b bool) any {
	if b {
		return 1
	}
	return 0
}

func checkCompare(t *testing.T, name string, op evalOperator, lhs, rhs any, supported bool, want bool) {
	t.Helper()
	got, err := op.Eval(lhs, rhs)
	if !supported {
		if err == nil {
			t.Errorf("%s(%T %v, %T %v): want an error, got %v", name, lhs, lhs, rhs, rhs, got)
		}
		return
	}
	if err != nil {
		t.Errorf("%s(%T %v, %T %v): unexpected error: %v", name, lhs, lhs, rhs, rhs, err)
		return
	}
	if got != boolAsResult(want) {
		t.Errorf("%s(%T %v, %T %v) = %v, want %v", name, lhs, lhs, rhs, rhs, got, boolAsResult(want))
	}
}

func TestCompareOperatorsEveryNumericPair(t *testing.T) {
	for _, lk := range numericCompareKinds {
		for _, rk := range numericCompareKinds {
			t.Run(fmt.Sprintf("%s_%s", lk, rk), func(t *testing.T) {
				forward := orderedPairs[lk][rk]
				swapped := orderedPairs[rk][lk]
				for _, p := range comparePoints {
					a, b := p[0], p[1]
					lhs, rhs := asCompareKind(lk, a), asCompareKind(rk, b)
					checkCompare(t, "<", &opLT{}, lhs, rhs, forward, a < b)
					checkCompare(t, "<=", &opLE{}, lhs, rhs, forward, a <= b)
					checkCompare(t, ">", &opGT{}, lhs, rhs, swapped, a > b)
					checkCompare(t, ">=", &opGE{}, lhs, rhs, swapped, a >= b)
					eq := equalityPairs[lk][rk]
					checkCompare(t, "==", &opEqual{}, lhs, rhs, eq, a == b)
					checkCompare(t, "!=", &opNotEqual{}, lhs, rhs, eq, a != b)
				}
			})
		}
	}
}

// The case the defect was found on: a text column against a double, with
// values that are not whole numbers, on both sides of each operator.
func TestCompareOperatorsTextAgainstDouble(t *testing.T) {
	cases := []struct {
		name string
		op   evalOperator
		lhs  any
		rhs  any
		want bool
	}{
		{"textcol > 1.5, textcol 2.25", &opGT{}, "2.25", 1.5, true},
		{"textcol > 1.5, textcol 0.75", &opGT{}, "0.75", 1.5, false},
		{"textcol > 1.5, textcol 1.5", &opGT{}, "1.5", 1.5, false},
		{"textcol >= 1.5, textcol 2.25", &opGE{}, "2.25", 1.5, true},
		{"textcol >= 1.5, textcol 0.75", &opGE{}, "0.75", 1.5, false},
		{"textcol >= 1.5, textcol 1.5", &opGE{}, "1.5", 1.5, true},
		{"textcol < 1.5, textcol 0.75", &opLT{}, "0.75", 1.5, true},
		{"textcol < 1.5, textcol 2.25", &opLT{}, "2.25", 1.5, false},
		{"textcol <= 1.5, textcol 1.5", &opLE{}, "1.5", 1.5, true},
		{"1.5 < textcol, textcol 2.25", &opLT{}, 1.5, "2.25", true},
		{"1.5 < textcol, textcol 0.75", &opLT{}, 1.5, "0.75", false},
		{"1.5 < textcol, textcol 1.5", &opLT{}, 1.5, "1.5", false},
		{"1.5 <= textcol, textcol 2.25", &opLE{}, 1.5, "2.25", true},
		{"1.5 <= textcol, textcol 0.75", &opLE{}, 1.5, "0.75", false},
		{"1.5 <= textcol, textcol 1.5", &opLE{}, 1.5, "1.5", true},
		{"1.5 > textcol, textcol 0.75", &opGT{}, 1.5, "0.75", true},
		{"1.5 > textcol, textcol 2.25", &opGT{}, 1.5, "2.25", false},
		{"1.5 >= textcol, textcol 1.5", &opGE{}, 1.5, "1.5", true},
		{"1.5 >= textcol, textcol 2.25", &opGE{}, 1.5, "2.25", false},
	}
	for _, c := range cases {
		got, err := c.op.Eval(c.lhs, c.rhs)
		if err != nil {
			t.Errorf("%s: unexpected error: %v", c.name, err)
			continue
		}
		if got != boolAsResult(c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, boolAsResult(c.want))
		}
	}
	// A text that is not a number is refused on either side
	for _, op := range []evalOperator{&opLT{}, &opLE{}, &opGT{}, &opGE{}} {
		if _, err := op.Eval(1.5, "abc"); err == nil {
			t.Errorf("%T(1.5, \"abc\"): want an error", op)
		}
		if _, err := op.Eval("abc", 1.5); err == nil {
			t.Errorf("%T(\"abc\", 1.5): want an error", op)
		}
	}
}

// Dates: a time.Time against a time.Time or a date string, either side.
func TestCompareOperatorsDates(t *testing.T) {
	early := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)
	late := time.Date(2022, 6, 30, 0, 0, 0, 0, time.UTC)
	text := map[time.Time]string{early: "2021-01-01", late: "2022-06-30"}
	points := [][2]time.Time{{early, late}, {late, early}, {early, early}}
	for _, p := range points {
		a, b := p[0], p[1]
		lt, le := a.Before(b), !b.Before(a)
		gt, ge := b.Before(a), !a.Before(b)
		sides := []struct {
			name     string
			lhs, rhs any
		}{
			{"time_time", a, b},
			{"time_string", a, text[b]},
			{"string_time", text[a], b},
		}
		for _, s := range sides {
			checkCompare(t, s.name+" <", &opLT{}, s.lhs, s.rhs, true, lt)
			checkCompare(t, s.name+" <=", &opLE{}, s.lhs, s.rhs, true, le)
			checkCompare(t, s.name+" >", &opGT{}, s.lhs, s.rhs, true, gt)
			checkCompare(t, s.name+" >=", &opGE{}, s.lhs, s.rhs, true, ge)
		}
	}
	// A date against a number is refused
	for _, op := range []evalOperator{&opLT{}, &opLE{}, &opGT{}, &opGE{}} {
		if _, err := op.Eval(early, 1.5); err == nil {
			t.Errorf("%T(time, 1.5): want an error", op)
		}
		if _, err := op.Eval(1.5, early); err == nil {
			t.Errorf("%T(1.5, time): want an error", op)
		}
	}
}

// A null on either side is false, never an error, for every comparison.
func TestCompareOperatorsNull(t *testing.T) {
	ops := map[string]evalOperator{
		"<": &opLT{}, "<=": &opLE{}, ">": &opGT{}, ">=": &opGE{}, "==": &opEqual{}, "!=": &opNotEqual{},
	}
	for name, op := range ops {
		for _, v := range []any{"2.5", 2, int64(2), 2.5, time.Now()} {
			for _, pair := range [][2]any{{nil, v}, {v, nil}} {
				got, err := op.Eval(pair[0], pair[1])
				if err != nil || got != 0 {
					t.Errorf("%s(%v, %v) = %v, %v; want 0, nil", name, pair[0], pair[1], got, err)
				}
			}
		}
	}
}

// Through the expression builder, as a pipeline configuration states it: a
// select of a column read as text against a double literal.
func TestCompareExpressionTextColumnAgainstDoubleLiteral(t *testing.T) {
	columns := map[string]int{"amount": 0}
	build := func(lhs, rhs ExpressionNode, op string) evalExpression {
		t.Helper()
		node := &ExpressionNode{Lhs: &lhs, Op: op, Rhs: &rhs}
		e, err := ExprBuilderContext{}.BuildExprNodeEvaluator("input", columns, node)
		if err != nil {
			t.Fatalf("while building %s: %v", op, err)
		}
		return e
	}
	col := ExpressionNode{Type: "select", Expr: "amount"}
	lit := ExpressionNode{Type: "value", Expr: "1.5"}
	cases := []struct {
		name   string
		expr   evalExpression
		amount string
		want   any
	}{
		{"amount > 1.5", build(col, lit, ">"), "2.25", 1},
		{"amount > 1.5", build(col, lit, ">"), "0.75", 0},
		{"amount >= 1.5", build(col, lit, ">="), "1.5", 1},
		{"amount >= 1.5", build(col, lit, ">="), "0.75", 0},
		{"1.5 < amount", build(lit, col, "<"), "2.25", 1},
		{"1.5 < amount", build(lit, col, "<"), "0.75", 0},
		{"1.5 <= amount", build(lit, col, "<="), "1.5", 1},
		{"1.5 <= amount", build(lit, col, "<="), "0.75", 0},
	}
	for _, c := range cases {
		got, err := c.expr.Eval([]any{c.amount})
		if err != nil {
			t.Errorf("%s, amount %s: unexpected error: %v", c.name, c.amount, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s, amount %s: got %v, want %v", c.name, c.amount, got, c.want)
		}
	}
}

// Signed against unsigned: by sign first. Until readCmpSides, an int or int64
// against a uint or uint64 held only when the int was above zero, so 0 < 5 and
// 0 == 0 were false, and a text against a uint was read as an int and then
// converted, so "-1" was a large unsigned number.
func TestCompareOperatorsSignedAgainstUnsigned(t *testing.T) {
	const maxUint64 = ^uint64(0)
	cases := []struct {
		lhs, rhs any
		lt, eq   bool
	}{
		{0, uint(5), true, false},
		{-1, uint(5), true, false},
		{-1, uint(0), true, false},
		{0, uint(0), false, true},
		{int64(0), uint64(0), false, true},
		{int64(-1), uint64(0), true, false},
		{int64(-1), maxUint64, true, false},
		{5, uint64(5), false, true},
		{7, uint(5), false, false},
		{uint(5), 0, false, false},
		{uint(0), -1, false, false},
		{uint64(0), int64(0), false, true},
		{maxUint64, int64(-1), false, false},
		{maxUint64, int64(1 << 62), false, false},
		{"-1", uint(0), true, false},
		{"-1", maxUint64, true, false},
		{"0", uint(0), false, true},
		{"18446744073709551615", maxUint64, false, true},
		{"18446744073709551614", maxUint64, true, false},
		{"2.9", uint(2), false, true},
		{uint(0), "-1", false, false},
		{maxUint64, "-1", false, false},
		{uint64(5), "5", false, true},
	}
	for _, c := range cases {
		checkCompare(t, "<", &opLT{}, c.lhs, c.rhs, true, c.lt)
		checkCompare(t, "<=", &opLE{}, c.lhs, c.rhs, true, c.lt || c.eq)
		checkCompare(t, "==", &opEqual{}, c.lhs, c.rhs, true, c.eq)
		checkCompare(t, "!=", &opNotEqual{}, c.lhs, c.rhs, true, !c.eq)
		// The mirror
		checkCompare(t, ">", &opGT{}, c.rhs, c.lhs, true, c.lt)
		checkCompare(t, ">=", &opGE{}, c.rhs, c.lhs, true, c.lt || c.eq)
		checkCompare(t, "== mirrored", &opEqual{}, c.rhs, c.lhs, true, c.eq)
	}
}

// Every pair of a pool of values of every type a comparison sees: a pair is
// accepted one way round exactly when it is accepted the other way round, and
// answered as its mirror is.
func TestCompareOperatorsEveryPairBothWays(t *testing.T) {
	day := time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)
	pool := []any{
		"abc", "2", "-1", "2.5", "2024-03-01", "2024-03-02",
		2, -1, int64(2), int64(-1), uint(2), uint(0), uint64(2), uint64(7),
		2.5, -1.0, 2.0, day, day.AddDate(0, 0, 1), true,
	}
	for _, a := range pool {
		for _, b := range pool {
			lt, ltErr := (&opLT{}).Eval(a, b)
			gt, gtErr := (&opGT{}).Eval(b, a)
			le, leErr := (&opLE{}).Eval(a, b)
			ge, geErr := (&opGE{}).Eval(b, a)
			eq, eqErr := (&opEqual{}).Eval(a, b)
			eqm, eqmErr := (&opEqual{}).Eval(b, a)
			ltm, ltmErr := (&opLT{}).Eval(b, a)
			name := fmt.Sprintf("(%T %v, %T %v)", a, a, b, b)
			if (ltErr == nil) != (ltmErr == nil) {
				t.Errorf("opLT%s: accepted one way round only: %v / %v", name, ltErr, ltmErr)
			}
			if (eqErr == nil) != (eqmErr == nil) {
				t.Errorf("opEqual%s: accepted one way round only: %v / %v", name, eqErr, eqmErr)
			}
			if (ltErr == nil) != (eqErr == nil) || (ltErr == nil) != (leErr == nil) {
				t.Errorf("%s: opLT, opLE and opEqual disagree on accepting: %v / %v / %v", name, ltErr, leErr, eqErr)
			}
			if ltErr != nil {
				if gtErr == nil || geErr == nil {
					t.Errorf("%s: opGT and opGE accept the swapped pair opLT and opLE refuse", name)
				}
				continue
			}
			if gtErr != nil || geErr != nil {
				t.Errorf("%s: opGT or opGE refuse the swapped pair: %v / %v", name, gtErr, geErr)
				continue
			}
			if lt != gt || le != ge || eq != eqm {
				t.Errorf("%s: a mirror answers differently: < %v > %v, <= %v >= %v, == %v %v", name, lt, gt, le, ge, eq, eqm)
			}
			// With no NaN and no two nearly equal doubles in the pool, exactly one
			// of a < b, a == b and b < a holds, and a <= b is a < b or a == b.
			holds := 0
			for _, v := range []any{lt, eq, ltm} {
				if ToBool(v) {
					holds++
				}
			}
			if holds != 1 {
				t.Errorf("%s: %d of a < b, a == b and b < a hold: %v %v %v", name, holds, lt, eq, ltm)
			}
			if ToBool(le) != (ToBool(lt) || ToBool(eq)) {
				t.Errorf("%s: <= is %v where < is %v and == is %v", name, le, lt, eq)
			}
		}
	}
}

// A text against a date, either way round: opEqual and opNotEqual read the
// text as a date, as they did with the date on the left. Until readCmpSides
// they refused a text on the left.
func TestCompareOperatorsTextEqualDate(t *testing.T) {
	day := time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		text string
		eq   bool
	}{{"2024-03-01", true}, {"2024-03-02", false}} {
		checkCompare(t, "text == date", &opEqual{}, c.text, day, true, c.eq)
		checkCompare(t, "date == text", &opEqual{}, day, c.text, true, c.eq)
		checkCompare(t, "text != date", &opNotEqual{}, c.text, day, true, !c.eq)
		checkCompare(t, "date != text", &opNotEqual{}, day, c.text, true, !c.eq)
	}
	for _, op := range []evalOperator{&opEqual{}, &opNotEqual{}} {
		if _, err := op.Eval("abc", day); err == nil {
			t.Errorf("%T(\"abc\", date): want an error", op)
		}
	}
}

// A double against a uint or uint64, and a uint or uint64 on the left, which
// were refused before readCmpSides.
func TestCompareOperatorsDoubleAgainstUnsigned(t *testing.T) {
	cases := []struct {
		lhs, rhs any
		lt, eq   bool
	}{
		{1.5, uint(2), true, false},
		{2.0, uint(2), false, true},
		{-0.5, uint64(0), true, false},
		{2.5, uint64(2), false, false},
		{uint(2), 2.5, true, false},
		{uint64(2), 2.0, false, true},
		{uint(2), int64(3), true, false},
		{uint64(3), uint(3), false, true},
	}
	for _, c := range cases {
		checkCompare(t, "<", &opLT{}, c.lhs, c.rhs, true, c.lt)
		checkCompare(t, "<=", &opLE{}, c.lhs, c.rhs, true, c.lt || c.eq)
		checkCompare(t, "==", &opEqual{}, c.lhs, c.rhs, true, c.eq)
		checkCompare(t, ">", &opGT{}, c.rhs, c.lhs, true, c.lt)
	}
}

// Two doubles that are nearly equal: opEqual answers true (rdf.NearlyEqual),
// and opLT and opLE compare them as Go's < and <= do. Unchanged by readCmpSides.
func TestCompareOperatorsNearlyEqualDoubles(t *testing.T) {
	a, b := 1.0, 1.0+1e-12
	checkCompare(t, "==", &opEqual{}, a, b, true, true)
	checkCompare(t, "<", &opLT{}, a, b, true, true)
	checkCompare(t, "<=", &opLE{}, b, a, true, false)
}

// The error texts: each names the two sides in the order given and, for a
// text that does not read as the other side's type, carries the parse error.
func TestCompareOperatorsErrorTexts(t *testing.T) {
	day := time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)
	const atoiAbc = `error parsing abc as int value: strconv.Atoi: parsing "abc": invalid syntax, also error parsing as float: strconv.ParseFloat: parsing "abc": invalid syntax`
	const floatAbc = `strconv.ParseFloat: parsing "abc": invalid syntax`
	cases := []struct {
		op       evalOperator
		lhs, rhs any
		want     string
	}{
		{&opLT{}, "abc", 2, "opLT string and int, string not an int: " + atoiAbc},
		{&opLT{}, 2, "abc", "opLT int and string, string not an int: " + atoiAbc},
		{&opLT{}, "abc", int64(2), "opLT string and int64, string not an int64: " + atoiAbc},
		{&opLT{}, int64(2), "abc", "opLT int64 and string, string not an int64: " + atoiAbc},
		{&opLE{}, int64(2), "abc", "opLE int64 and string, string not an int64: " + atoiAbc},
		{&opLE{}, "abc", 2, "opLE string and int, string not an int: " + atoiAbc},
		{&opLT{}, "abc", uint(2), "opLT string and uint, string not a uint: " + atoiAbc},
		{&opEqual{}, "abc", uint(2), "opEqual string and uint, string not a uint: " + atoiAbc},
		{&opEqual{}, uint64(2), "abc", "opEqual uint64 and string, string not a uint64: " + atoiAbc},
		{&opEqual{}, "abc", 2, "opEqual string and int, string not an int: " + atoiAbc},
		{&opLT{}, "abc", 1.5, "opLT string and double, string not a double: " + floatAbc},
		{&opLE{}, 1.5, "abc", "opLE double and string, string not a double: " + floatAbc},
		{&opEqual{}, "abc", day, `opEqual string and datetime, string not a datetime: ParseDate: Argument is not in a valid date format (min 8 char): abc`},
		{&opLT{}, day, 1.5, "opLT datetime and float64, rejected"},
		{&opLT{}, 1.5, day, "opLT float64 and time.Time, rejected"},
		{&opLT{}, true, "abc", "opLT incompatible types: bool and string, rejected"},
		{&opLE{}, "abc", true, "opLE string and bool, rejected"},
		{&opEqual{}, uint(2), true, "opEqual uint and bool, rejected"},
		{&opGT{}, 2, "abc", "opGT Eval using opLT: opLT string and int, string not an int: " + atoiAbc},
		{&opGE{}, "abc", int64(2), "opGE Eval using opLE: opLE int64 and string, string not an int64: " + atoiAbc},
		{&opNotEqual{}, "abc", 2, "opNotEqual Eval using opEqual: opEqual string and int, string not an int: " + atoiAbc},
	}
	for _, c := range cases {
		_, err := c.op.Eval(c.lhs, c.rhs)
		if err == nil {
			t.Errorf("%T(%v, %v): want the error %q", c.op, c.lhs, c.rhs, c.want)
			continue
		}
		if err.Error() != c.want {
			t.Errorf("%T(%v, %v):\n got %q\nwant %q", c.op, c.lhs, c.rhs, err.Error(), c.want)
		}
	}
}
