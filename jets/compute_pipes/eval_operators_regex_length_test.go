package compute_pipes

import (
	"fmt"
	"sync"
	"testing"
)

// TestOpApplyRegexPatternPerRow: one APPLY_REGEX evaluator, its pattern read from
// a column, applies each row's own pattern. It once kept the first pattern it
// compiled (a field set on the first call and never compared), so the second
// and third rows below were matched against the first row's pattern.
func TestOpApplyRegexPatternPerRow(t *testing.T) {
	spec := &ExpressionNode{
		Lhs: &ExpressionNode{Type: "select", Expr: "code"},
		Op:  "APPLY_REGEX",
		Rhs: &ExpressionNode{Type: "select", Expr: "pattern"},
	}
	columns := map[string]int{"code": 0, "pattern": 1}
	eval, err := ExprBuilderContext{}.BuildExprNodeEvaluator("source1", columns, spec)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	rows := []struct {
		code, pattern string
		want          any
	}{
		{"AB123", "^[A-Z]+", "AB"},
		{"AB123", "[0-9]+$", "123"},
		{"AB123", "^[0-9]", nil},
		{"AB123", "^[A-Z]+", "AB"},
	}
	for i, r := range rows {
		got, err := eval.Eval([]any{r.code, r.pattern})
		if err != nil {
			t.Fatalf("row %d: %v", i, err)
		}
		if got != r.want {
			t.Errorf("row %d: APPLY_REGEX(%q, %q) = %v, want %v", i, r.code, r.pattern, got, r.want)
		}
	}
}

// TestOpApplyRegexConstantPatternCompiledOnce: a constant pattern is compiled
// once and kept, so later rows reuse the same compiled expression.
func TestOpApplyRegexConstantPatternCompiledOnce(t *testing.T) {
	op := &opApplyRegex{}
	pattern := "^[A-Z]{2}"
	if _, err := op.Eval("AB1", pattern); err != nil {
		t.Fatal(err)
	}
	first := op.last.Load()
	if first == nil || first.String() != pattern {
		t.Fatalf("after the first row the kept pattern is %v, want %q", first, pattern)
	}
	for _, s := range []string{"CD2", "x", "EF3"} {
		if _, err := op.Eval(s, pattern); err != nil {
			t.Fatal(err)
		}
		if op.last.Load() != first {
			t.Fatalf("a constant pattern was compiled again on %q", s)
		}
	}
}

// TestOpApplyRegexSharedEvaluator: an evaluator shared by goroutines, each with
// its own pattern, gives each its own pattern's result. Run with -race: the kept
// pattern is written and read concurrently.
func TestOpApplyRegexSharedEvaluator(t *testing.T) {
	op := &opApplyRegex{}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			pattern := fmt.Sprintf("x%d+", g)
			text := fmt.Sprintf("a x%d%d%d b", g, g, g)
			want := fmt.Sprintf("x%d%d%d", g, g, g)
			for i := 0; i < 500; i++ {
				got, err := op.Eval(text, pattern)
				if err != nil {
					errs <- err
					return
				}
				if got != want {
					errs <- fmt.Errorf("goroutine %d: APPLY_REGEX(%q, %q) = %v, want %s", g, text, pattern, got, want)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// TestOpLength: a text's length and a null are as they were; an array gives its
// number of elements, every element counted; any other type is refused.
func TestOpLength(t *testing.T) {
	op := &opLength{}
	tests := []struct {
		name    string
		arg     any
		want    any
		wantErr bool
	}{
		{"text", "abcde", 5, false},
		{"empty text", "", 0, false},
		{"null", nil, 0, false},
		{"array", []any{"A1", "B2", "C3"}, 3, false},
		{"array with null and blank elements", []any{"A1", nil, "", " "}, 4, false},
		{"empty array", []any{}, 0, false},
		{"array of texts", []string{"A1", "B2"}, 2, false},
		{"number", 12, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := op.Eval(tt.arg, nil)
			if (err != nil) != tt.wantErr {
				t.Fatalf("LENGTH(%v) error = %v, wantErr %v", tt.arg, err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("LENGTH(%v) = %v, want %v", tt.arg, got, tt.want)
			}
		})
	}
}
