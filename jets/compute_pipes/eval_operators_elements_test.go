package compute_pipes

import (
	"testing"
	"time"
)

func TestOpCountElements(t *testing.T) {
	op := &opCountElements{}
	tests := []struct {
		name string
		lhs  any
		want int
	}{
		{"nil", nil, 0},
		{"one value", "A1", 1},
		{"a blank text", "  ", 0},
		{"a number", 12, 1},
		{"an array", []any{"A1", "B2", "C3"}, 3},
		{"an array with nil and blank elements", []any{"A1", nil, "", " ", "B2"}, 2},
		{"an empty array", []any{}, 0},
		{"a string slice", []string{"A1", "", "B2"}, 2},
		{"an array of dates", []any{time.Date(2024, 11, 6, 0, 0, 0, 0, time.UTC), nil}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := op.Eval(tt.lhs, nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOpCountMatchingRegex(t *testing.T) {
	op := &opCountMatchingRegex{}
	tests := []struct {
		name    string
		lhs     any
		rhs     any
		want    any
		wantErr bool
	}{
		{"nil value", nil, "^[0-9]{3}$", 0, false},
		{"nil pattern", []any{"123"}, nil, nil, false},
		{"one value that matches", "123", "^[0-9]{3}$", 1, false},
		{"one value that does not", "12A", "^[0-9]{3}$", 0, false},
		{"an array", []any{"0123", "123", "12", nil, "", "999"}, "^0?[0-9]{3}$", 3, false},
		{"the whole element must match when anchored", []any{"A123", "123"}, "^[0-9]{3}$", 1, false},
		{"unanchored matches a part", []any{"A123", "123"}, "[0-9]{3}", 2, false},
		{"a number is matched as its text", []any{123, 45}, "^[0-9]{3}$", 1, false},
		{"a date is matched as its text", []any{time.Date(2024, 11, 6, 0, 0, 0, 0, time.UTC)}, "^2024-11-06$", 1, false},
		{"a pattern that is not a text", []any{"123"}, 3, nil, true},
		{"a lookahead is refused, as RE2 has none", []any{"ZZ1"}, "^(?!ZZ).", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := op.Eval(tt.lhs, tt.rhs)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// TestOpCountMatchingRegexPatternPerCall checks that each call reads its own
// pattern, so a pattern may come from a column and differ from row to row.
func TestOpCountMatchingRegexPatternPerCall(t *testing.T) {
	op := &opCountMatchingRegex{}
	if got, _ := op.Eval([]any{"123", "ABC"}, "^[0-9]+$"); got != 1 {
		t.Fatalf("first pattern: got %v, want 1", got)
	}
	if got, _ := op.Eval([]any{"123", "ABC", "DEF"}, "^[A-Z]+$"); got != 2 {
		t.Fatalf("second pattern: got %v, want 2", got)
	}
}

// TestElementOperatorsInAnExpression builds the expression a pipeline would
// write to count the elements of an array column that fail a pattern:
// COUNT_ELEMENTS(codes) - COUNT_MATCHING_REGEX(codes, pattern), with the
// pattern read from another column.
func TestElementOperatorsInAnExpression(t *testing.T) {
	columns := map[string]int{"codes": 0, "pattern": 1}
	spec := &ExpressionNode{
		Lhs: &ExpressionNode{Op: "count_elements", Arg: &ExpressionNode{Type: "select", Expr: "codes"}},
		Op:  "-",
		Rhs: &ExpressionNode{
			Lhs: &ExpressionNode{Type: "select", Expr: "codes"},
			Op:  "COUNT_MATCHING_REGEX",
			Rhs: &ExpressionNode{Type: "select", Expr: "pattern"},
		},
	}
	eval, err := ExprBuilderContext(nil).BuildExprNodeEvaluator("test", columns, spec)
	if err != nil {
		t.Fatalf("building the expression: %v", err)
	}
	rows := []struct {
		row  []any
		want int
	}{
		{[]any{[]any{"A10", "B20", "ZZ9", "c3"}, "^[A-Z][0-9]+$"}, 2},
		{[]any{"A10", "^[A-Z][0-9]+$"}, 0},
		{[]any{nil, "^[A-Z][0-9]+$"}, 0},
		{[]any{[]any{"123", "12"}, "^[0-9]{3}$"}, 1},
	}
	for i, r := range rows {
		got, err := eval.Eval(r.row)
		if err != nil {
			t.Fatalf("row %d: %v", i, err)
		}
		if got != r.want {
			t.Errorf("row %d: got %v (%T), want %v", i, got, got, r.want)
		}
	}
}
