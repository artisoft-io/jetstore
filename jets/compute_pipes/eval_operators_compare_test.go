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

// orderedPairs are the pairs of kinds opLT and opLE accept, as their type
// switches do: a pair not listed is rejected with an error. opGT and opGE
// accept a pair when opLT and opLE accept it swapped.
var orderedPairs = map[compareKind]map[compareKind]bool{
	kString:  {kString: true, kInt: true, kUint: true, kInt64: true, kUint64: true, kFloat64: true},
	kInt:     {kString: true, kInt: true, kUint: true, kInt64: true, kUint64: true, kFloat64: true},
	kInt64:   {kString: true, kInt: true, kUint: true, kInt64: true, kUint64: true, kFloat64: true},
	kFloat64: {kString: true, kInt: true, kInt64: true, kFloat64: true},
}

// equalityPairs are the pairs of kinds opEqual accepts, as its type switch does.
var equalityPairs = orderedPairs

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
