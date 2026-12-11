package compute_pipes

import (
	"bytes"
	"encoding/json"
	"log"
	"strings"
	"testing"
	"time"
)

// Tests for the aggregate column evaluators (min, max, sum, avrg) when a value
// cannot be converted to the aggregate's type, or cannot be compared or added to
// the value the aggregate already holds. Such a value is ignored and logged: it
// must not fail the pipeline, and it must not change the value held.

// aggColumns are the input columns of the tests: a kind telling which branch of
// a case applies, and two values.
var aggColumns = map[string]int{"kind": 0, "lo": 1, "hi": 2}

// buildAggEvals builds the aggregate's column evaluators from their json spec,
// with an output channel of the same columns.
func buildAggEvals(t *testing.T, specJson string) []TransformationColumnEvaluator {
	t.Helper()
	var specs []TransformationColumnSpec
	if err := json.Unmarshal([]byte(specJson), &specs); err != nil {
		t.Fatalf("unmarshal spec: %v", err)
	}
	columns := &aggColumns
	source := &InputChannel{Name: "in", Columns: columns, Config: &ChannelSpec{Name: "in"}}
	outCh := &OutputChannel{Name: "agg", Columns: columns, Config: &ChannelSpec{Name: "agg"}}
	ctx := &BuilderContext{}
	evals := make([]TransformationColumnEvaluator, 0, len(specs))
	for i := range specs {
		ev, err := ctx.BuildTransformationColumnEvaluator(source, outCh, &specs[i])
		if err != nil {
			t.Fatalf("BuildTransformationColumnEvaluator: %v", err)
		}
		evals = append(evals, ev)
	}
	return evals
}

// runAgg feeds the rows to the evaluators as the aggregate operator does, and
// returns the aggregated row. It fails the test on the first error.
func runAgg(t *testing.T, evals []TransformationColumnEvaluator, rows [][]any) []any {
	t.Helper()
	current := make([]any, len(aggColumns))
	for r := range rows {
		for _, ev := range evals {
			if err := ev.Update(&current, &rows[r]); err != nil {
				t.Fatalf("row %d: Update returned an error, the pipeline would fail: %v", r, err)
			}
		}
	}
	for _, ev := range evals {
		if err := ev.Done(&current); err != nil {
			t.Fatalf("Done: %v", err)
		}
	}
	return current
}

// captureLog redirects the standard logger for the duration of the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &buf
}

// A case whose branches aggregate one output column as different types: dates
// in one branch, doubles in the other, text lengths (int) otherwise.
const mixedRangeSpec = `[{
  "type": "case",
  "case_expr": [
    {"when": {"lhs": {"type": "select", "expr": "kind"}, "op": "==", "rhs": {"type": "value", "expr": "'date'"}},
     "then": [
       {"name": "lo", "type": "min", "expr": "lo", "as_rdf_type": "date"},
       {"name": "hi", "type": "max", "expr": "hi", "as_rdf_type": "date"}]},
    {"when": {"lhs": {"type": "select", "expr": "kind"}, "op": "==", "rhs": {"type": "value", "expr": "'double'"}},
     "then": [
       {"name": "lo", "type": "min", "expr": "lo", "as_rdf_type": "double"},
       {"name": "hi", "type": "max", "expr": "hi", "as_rdf_type": "double"}]}
  ],
  "else_expr": [
    {"name": "lo", "type": "min", "expr": "lo", "as_rdf_type": "int"},
    {"name": "hi", "type": "max", "expr": "hi", "as_rdf_type": "int"}]
}]`

// A date held, then a double branch with "0": this failed the pipeline with
// "case_expr then clause #1: ParseDate: Argument is not in a valid date format
// (min 8 char): 0".
func TestAggregateCaseDateThenDoubleDoesNotFail(t *testing.T) {
	captureLog(t)
	evals := buildAggEvals(t, mixedRangeSpec)
	got := runAgg(t, evals, [][]any{
		{"date", "2024-03-01", "2024-05-01"},
		{"double", "0", "7"},
		{"date", "2024-01-15", "2024-02-01"},
	})
	lo, ok := got[1].(time.Time)
	if !ok || lo.Format("2006-01-02") != "2024-01-15" {
		t.Errorf("lo = %v (%T), want the date 2024-01-15", got[1], got[1])
	}
	hi, ok := got[2].(time.Time)
	if !ok || hi.Format("2006-01-02") != "2024-05-01" {
		t.Errorf("hi = %v (%T), want the date 2024-05-01", got[2], got[2])
	}
}

// A double held, then a date: the date failed ParseFloat.
func TestAggregateCaseDoubleThenDateDoesNotFail(t *testing.T) {
	captureLog(t)
	evals := buildAggEvals(t, mixedRangeSpec)
	got := runAgg(t, evals, [][]any{
		{"double", "3", "7"},
		{"date", "2024-03-01", "2024-05-01"},
		{"double", "1.5", "9"},
	})
	if got[1] != 1.5 || got[2] != 9.0 {
		t.Errorf("range = %v..%v, want 1.5..9", got[1], got[2])
	}
}

// A text length (int) held, then a date: the date failed Atoi, and the min of
// the value held and 0 was written before the error was returned.
func TestAggregateCaseIntThenDateDoesNotFail(t *testing.T) {
	captureLog(t)
	evals := buildAggEvals(t, mixedRangeSpec)
	got := runAgg(t, evals, [][]any{
		{"text", "3", "12"},
		{"date", "2024-03-01", "2024-05-01"},
	})
	if got[1] != 3 || got[2] != 12 {
		t.Errorf("range = %v..%v, want 3..12", got[1], got[2])
	}
}

// A first value that does not cast is ignored, and the next one starts the range.
func TestAggregateMinFirstValueDoesNotCast(t *testing.T) {
	captureLog(t)
	evals := buildAggEvals(t, `[{"name": "lo", "type": "min", "expr": "lo", "as_rdf_type": "double"}]`)
	got := runAgg(t, evals, [][]any{
		{nil, "abc", nil},
		{nil, "5", nil},
		{nil, "2", nil},
	})
	if got[1] != 2.0 {
		t.Errorf("lo = %v (%T), want 2", got[1], got[1])
	}
}

// Values that agree with each other aggregate as before.
func TestAggregateValidValuesUnchanged(t *testing.T) {
	buf := captureLog(t)
	evals := buildAggEvals(t, `[
	  {"name": "kind", "type": "sum", "expr": "kind", "as_rdf_type": "int"},
	  {"name": "lo", "type": "min", "expr": "lo", "as_rdf_type": "date"},
	  {"name": "hi", "type": "max", "expr": "hi", "as_rdf_type": "double"}]`)
	got := runAgg(t, evals, [][]any{
		{"1", "2024-03-01", "1.5"},
		{"2", "2023-12-31", "-4"},
		{"3", "2024-01-01", "10"},
	})
	if got[0] != 6 {
		t.Errorf("sum = %v, want 6", got[0])
	}
	if lo, ok := got[1].(time.Time); !ok || lo.Format("2006-01-02") != "2023-12-31" {
		t.Errorf("min = %v, want 2023-12-31", got[1])
	}
	if got[2] != 10.0 {
		t.Errorf("max = %v, want 10", got[2])
	}
	if buf.Len() != 0 {
		t.Errorf("nothing should be logged, got: %s", buf.String())
	}
}

// A value sum cannot add is ignored; the sum of the others stands.
func TestAggregateSumIgnoresInvalidValue(t *testing.T) {
	buf := captureLog(t)
	evals := buildAggEvals(t, `[{"name": "hi", "type": "sum", "expr": "hi", "as_rdf_type": "double"}]`)
	got := runAgg(t, evals, [][]any{
		{nil, nil, "2.5"},
		{nil, nil, "n/a"},
		{nil, nil, "4"},
	})
	if got[2] != 6.5 {
		t.Errorf("sum = %v, want 6.5", got[2])
	}
	if !strings.Contains(buf.String(), "n/a") {
		t.Errorf("the ignored value should be logged, got: %q", buf.String())
	}
}

// A value avrg cannot use is ignored, and does not count as a sample.
func TestAggregateAvrgIgnoresInvalidValue(t *testing.T) {
	captureLog(t)
	evals := buildAggEvals(t, `[{"name": "hi", "type": "avrg", "expr": "hi", "as_rdf_type": "double"}]`)
	got := runAgg(t, evals, [][]any{
		{nil, nil, "2"},
		{nil, nil, "x"},
		{nil, nil, "4"},
	})
	// Two samples: alpha = 2/3, so 2/3*4 + 1/3*2.
	want := 2.0/3.0*4.0 + 1.0/3.0*2.0
	if v, ok := got[2].(float64); !ok || v < want-1e-9 || v > want+1e-9 {
		t.Errorf("avrg = %v, want %v", got[2], want)
	}
}

// The ignored values are logged up to a limit per aggregate, then once to say
// the reporting stops.
func TestAggregateIgnoredValuesLogIsCapped(t *testing.T) {
	buf := captureLog(t)
	evals := buildAggEvals(t, `[{"name": "hi", "type": "sum", "expr": "hi", "as_rdf_type": "double"}]`)
	rows := [][]any{{nil, nil, "1"}}
	for range maxAggregateRejectsLogged + 5 {
		rows = append(rows, []any{nil, nil, "bad"})
	}
	got := runAgg(t, evals, rows)
	if got[2] != 1.0 {
		t.Errorf("sum = %v, want 1", got[2])
	}
	out := buf.String()
	if n := strings.Count(out, "value ignored"); n != maxAggregateRejectsLogged {
		t.Errorf("logged %d ignored values, want %d:\n%s", n, maxAggregateRejectsLogged, out)
	}
	if strings.Count(out, "stop reporting") != 1 {
		t.Errorf("want one line saying the reporting stops:\n%s", out)
	}
}

// whereLoIsZero is a where comparing the text column lo with a number, as a
// count of zero values does: a value of lo that does not read as a number
// cannot be compared.
const whereLoIsZero = `{"lhs": {"type": "select", "expr": "lo"}, "op": "==", "rhs": {"type": "value", "expr": "0.00"}}`

// A row for which an aggregate's where cannot be evaluated does not match the
// where: it is skipped and logged, and the pipeline does not fail. Every
// aggregate type evaluates its where the same way.
func TestAggregateWhereErrorSkipsRow(t *testing.T) {
	rows := [][]any{
		{nil, "0", "2"},
		{nil, "abc", "100"}, // where cannot be evaluated: skipped
		{nil, "0.0", "4"},
		{nil, "30", "8"}, // where is false
	}
	cases := []struct {
		op, asRdfType string
		want          any
	}{
		{"count", "", int64(2)},
		{"distinct_count", "", int64(2)},
		{"sum", "double", 6.0},
		{"min", "double", 2.0},
		{"max", "double", 4.0},
		{"avrg", "double", 2.0/3.0*4.0 + 1.0/3.0*2.0},
	}
	for _, c := range cases {
		t.Run(c.op, func(t *testing.T) {
			buf := captureLog(t)
			cast := ""
			if c.asRdfType != "" {
				cast = `"as_rdf_type": "` + c.asRdfType + `", `
			}
			evals := buildAggEvals(t, `[{"name": "hi", "type": "`+c.op+`", "expr": "hi", `+cast+`"where": `+whereLoIsZero+`}]`)
			got := runAgg(t, evals, rows)
			switch want := c.want.(type) {
			case float64:
				if v, ok := got[2].(float64); !ok || v < want-1e-9 || v > want+1e-9 {
					t.Errorf("%s = %v (%T), want %v", c.op, got[2], got[2], want)
				}
			default:
				if got[2] != want {
					t.Errorf("%s = %v (%T), want %v", c.op, got[2], got[2], want)
				}
			}
			out := buf.String()
			if n := strings.Count(out, "row skipped"); n != 1 {
				t.Errorf("logged %d skipped rows, want 1:\n%s", n, out)
			}
			if !strings.Contains(out, c.op+" aggregate on column 'hi'") {
				t.Errorf("the log does not name the aggregate and its column:\n%s", out)
			}
		})
	}
}

// A where whose operand casts a column with as_rdf_type skips the row whose
// value does not cast, as a where comparing a number of days does.
func TestAggregateWhereCastErrorSkipsRow(t *testing.T) {
	captureLog(t)
	evals := buildAggEvals(t, `[{"name": "hi", "type": "count", "expr": "*", "where":
	  {"lhs": {"type": "select", "expr": "lo", "as_rdf_type": "int"}, "op": "==", "rhs": {"type": "value", "expr": "3"}}}]`)
	got := runAgg(t, evals, [][]any{
		{nil, "3", nil},
		{nil, "three", nil},
		{nil, " 3", nil},
		{nil, "4", nil},
	})
	if got[2] != int64(2) {
		t.Errorf("count = %v, want 2", got[2])
	}
}

// The skipped rows are logged up to a limit per aggregate, then once to say
// the reporting stops.
func TestAggregateWhereSkippedRowsLogIsCapped(t *testing.T) {
	buf := captureLog(t)
	evals := buildAggEvals(t, `[{"name": "hi", "type": "count", "expr": "*", "where": `+whereLoIsZero+`}]`)
	rows := [][]any{{nil, "0", nil}}
	for range maxAggregateRejectsLogged + 5 {
		rows = append(rows, []any{nil, "bad", nil})
	}
	got := runAgg(t, evals, rows)
	if got[2] != int64(1) {
		t.Errorf("count = %v, want 1", got[2])
	}
	out := buf.String()
	if n := strings.Count(out, "row skipped"); n != maxAggregateRejectsLogged {
		t.Errorf("logged %d skipped rows, want %d:\n%s", n, maxAggregateRejectsLogged, out)
	}
	if strings.Count(out, "stop reporting") != 1 {
		t.Errorf("want one line saying the reporting stops:\n%s", out)
	}
}
