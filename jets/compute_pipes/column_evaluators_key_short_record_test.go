package compute_pipes

import (
	"fmt"
	"testing"

	"github.com/aws/jsii-runtime-go"
)

// Tests for the hash and map_reduce column evaluators on a record too short to
// have a key column, which every key path reads as a null there (the expr of the
// hash operator, as a hash and as a domain key, and map_reduce's map_on, as the
// composite and domain-key paths already did); and for the alternate key behind
// a composite_expr, used when the composite key is empty.

// The expr of the hash operator reads a column past the end of the record as a
// null: as a hash, the hash of a null (here with no partitions, 0), and as a
// domain key, an empty domain key value, as a null part of a composite key
// writes (with none, the empty value; otherwise its hash, as a one-column
// composite_expr gives). Until 2026-11-29 both were an error, which stopped the
// step.
func TestHashExprShortRecordReadsANull(t *testing.T) {
	ctx := &BuilderContext{done: make(chan struct{})}
	for _, override := range []string{"none", "sha1"} {
		source := shortRecordSource(override)
		h, err := ctx.NewHashEvaluator(source, &HashExpression{Expr: "b", NoPartitions: true})
		if err != nil {
			t.Fatal(err)
		}
		var got any
		noPanic(t, "expr hash", func() { got, err = h.ComputeHash([]any{"r2"}) })
		if err != nil {
			t.Errorf("%s: expr hash of a short record: %v", override, err)
		}
		want, _ := h.ComputeHash([]any{"r2", nil, nil})
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: expr hash of a short record %v, of a null %v", override, got, want)
		}

		dk, err := ctx.NewHashEvaluator(source, &HashExpression{Expr: "b", ComputeDomainKey: true})
		if err != nil {
			t.Fatal(err)
		}
		noPanic(t, "expr domain key", func() { got, err = dk.ComputeHash([]any{"r2"}) })
		if err != nil {
			t.Errorf("%s: expr domain key of a short record: %v", override, err)
		}
		comp, err := ctx.NewHashEvaluator(source, &HashExpression{CompositeExpr: []string{"b"}, ComputeDomainKey: true})
		if err != nil {
			t.Fatal(err)
		}
		want, _ = comp.ComputeHash([]any{"r2"})
		if got != want || (override == "none" && got != "") {
			t.Errorf("%s: expr domain key of a short record %q, want %q", override, got, want)
		}
	}
}

// An alternate_composite_expr behind a composite_expr is used when the composite
// key is empty, every part having written nothing; it is not used when any part
// wrote something. Until 2026-11-29 it was never used, and every such record
// hashed as the empty key. With no alternate key, the empty key is hashed as
// before, and an expr behind an alternate key works as before.
func TestHashCompositeAlternateKeyUsedWhenEmpty(t *testing.T) {
	ctx := &BuilderContext{done: make(chan struct{})}
	source := shortRecordSource("none")
	withAlt, err := ctx.NewHashEvaluator(source, &HashExpression{
		CompositeExpr: []string{"a", "format_date(b)"}, AlternateCompositeExpr: []string{"seq"}, NoPartitions: true})
	if err != nil {
		t.Fatal(err)
	}
	noAlt, err := ctx.NewHashEvaluator(source, &HashExpression{
		CompositeExpr: []string{"a", "format_date(b)"}, NoPartitions: true})
	if err != nil {
		t.Fatal(err)
	}
	exprAlt, err := ctx.NewHashEvaluator(source, &HashExpression{
		Expr: "a", AlternateCompositeExpr: []string{"seq"}, NoPartitions: true})
	if err != nil {
		t.Fatal(err)
	}
	hashOf := func(h *HashEvaluator, record ...any) any {
		t.Helper()
		v, err := h.ComputeHash(record)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	altKey := *EvalHash([]byte("R1"), 0) // seq, upper-cased
	emptyKey := *EvalHash([]byte{}, 0)
	for _, tc := range []struct {
		name   string
		h      *HashEvaluator
		record []any
		want   any
	}{
		{"every part empty", withAlt, []any{"r1", nil, "not a date"}, altKey},
		{"a short record", withAlt, []any{"r1"}, altKey},
		{"one part written", withAlt, []any{"r1", "x", nil}, *EvalHash([]byte("X"), 0)},
		{"no alternate key", noAlt, []any{"r1", nil, nil}, emptyKey},
		{"expr null", exprAlt, []any{"r1", nil}, altKey},
		{"expr written", exprAlt, []any{"r1", "x"}, *EvalHash("x", 0)},
	} {
		if got := hashOf(tc.h, tc.record...); fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// mapReduceCountOn builds a map_reduce counting records by map_on key, with
// alternate_map_on alt when it is not empty, over the columns key, name.
func mapReduceCountOn(t *testing.T, alt []string) TransformationColumnEvaluator {
	t.Helper()
	ctx := &BuilderContext{}
	inputColumns := map[string]int{"key": 0, "name": 1}
	outputColumns := map[string]int{"nbr_keys": 0}
	ce, err := ctx.BuildMapReduceTCEvaluator(
		&InputChannel{Name: "input", Columns: &inputColumns, Config: &ChannelSpec{}},
		&OutputChannel{Name: "output", Columns: &outputColumns, Config: &ChannelSpec{}},
		&TransformationColumnSpec{
			Type:           "map_reduce",
			MapOn:          jsii.String("name"),
			AlternateMapOn: alt,
			ApplyMap:       []TransformationColumnSpec{{Name: "record_count", Type: "count", Expr: jsii.String("*")}},
			ApplyReduce:    []TransformationColumnSpec{{Name: "nbr_keys", Type: "count", Expr: jsii.String("*")}},
		})
	if err != nil {
		t.Fatal(err)
	}
	return ce
}

// map_reduce reads a map_on column past the end of the record as a null: the
// record is mapped on its alternate key, or, with none, not mapped, as a record
// whose map_on is null. Until 2026-11-29 it panicked (index out of range).
func TestMapReduceShortRecordReadsANull(t *testing.T) {
	for _, tc := range []struct {
		name string
		alt  []string
		want int
	}{
		// r1 and r2 by name; r3 short, by its key k3 or not at all.
		{"no alternate key", nil, 2},
		{"alternate key", []string{"key"}, 3},
	} {
		ce := mapReduceCountOn(t, tc.alt)
		for _, r := range [][]any{{"k1", "a"}, {"k2", "b"}, {"k3"}} {
			record := r
			var err error
			noPanic(t, tc.name, func() { err = ce.Update(nil, &record) })
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
		}
		out := make([]any, 1)
		if err := ce.Done(&out); err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(out[0]) != fmt.Sprint(tc.want) {
			t.Errorf("%s: %v keys, want %d", tc.name, out[0], tc.want)
		}
	}
}

// issue is one row issue a sink received.
type issue struct{ column, message string }

func collectIssues(issues *[]issue) rowIssueSink {
	return func(column, message string) { *issues = append(*issues, issue{column, message}) }
}

// Every key path reports a record too short to have a key column to its sink,
// naming the column and the record's length, and reports nothing for a record
// that has its key columns, or with no sink.
func TestKeyShortRecordReportsARowIssue(t *testing.T) {
	ctx := &BuilderContext{done: make(chan struct{})}
	source := shortRecordSource("sha1")
	for _, tc := range []struct {
		name     string
		expr     *HashExpression
		column   string
		position int
	}{
		{"expr", &HashExpression{Expr: "b", NoPartitions: true}, "b", 2},
		{"expr as a domain key", &HashExpression{Expr: "b", ComputeDomainKey: true}, "b", 2},
		{"composite_expr", &HashExpression{CompositeExpr: []string{"seq", "format_date(b)"}, NoPartitions: true}, "b", 2},
		{"composite_expr as a domain key", &HashExpression{CompositeExpr: []string{"seq", "b"}, ComputeDomainKey: true}, "b", 2},
		{"domain_key", &HashExpression{DomainKey: "AB", ComputeDomainKey: true}, "a, b", 1},
		{"alternate_composite_expr", &HashExpression{Expr: "seq", AlternateCompositeExpr: []string{"remove_mi(a)"}, NoPartitions: true}, "a", 1},
	} {
		h, err := ctx.NewHashEvaluator(source, tc.expr)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		record := []any{"r1"}
		if tc.name == "alternate_composite_expr" {
			record = []any{nil}
		}
		// No sink: nothing to report to, and no error.
		if _, err := h.ComputeHash(record); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		var issues []issue
		ce := &hashColumnEval{hashEvaluator: h}
		reportRowIssuesTo(ce, collectIssues(&issues))
		if _, err := h.ComputeHash(record); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if _, err := h.ComputeHash([]any{"r1", "x", "2001-01-01"}); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if len(issues) != 1 {
			t.Fatalf("%s: %d issues, want 1: %v", tc.name, len(issues), issues)
		}
		if issues[0].column != tc.column {
			t.Errorf("%s: issue on column %q, want %q", tc.name, issues[0].column, tc.column)
		}
		want := fmt.Sprintf("hash: no key column %s (position %d) in a record of length 1; read as null", tc.column, tc.position)
		if tc.column == "a, b" {
			want = "hash: no key columns a (position 1), b (position 2) in a record of length 1; read as null"
		}
		if issues[0].message != want {
			t.Errorf("%s:\n got  %q\n want %q", tc.name, issues[0].message, want)
		}
	}

	// map_reduce, its map_on and its alternate_map_on.
	var issues []issue
	ce := mapReduceCountOn(t, []string{"remove_mi(name)"})
	reportRowIssuesTo(ce, collectIssues(&issues))
	for _, r := range [][]any{{"k1", "a"}, {"k2"}} {
		record := r
		if err := ce.Update(nil, &record); err != nil {
			t.Fatal(err)
		}
	}
	want := []issue{{"name", "map_reduce: no key column name (position 1) in a record of length 1; read as null"}}
	if fmt.Sprint(issues) != fmt.Sprint(want) {
		t.Errorf("map_reduce: issues %v, want %v", issues, want)
	}
}

// map_record writes a key's row issue to its error channel, naming the column
// and the record's length, and the record goes on with the hash of a null. A
// hash column behind a case column reports the same way.
func TestMapRecordWritesAShortRecordKeyToItsErrorChannel(t *testing.T) {
	hashSpec := TransformationColumnSpec{Name: "h", Type: "hash",
		HashExpr: &HashExpression{Expr: "key2", NoPartitions: true}}
	for _, tc := range []struct {
		name string
		col  TransformationColumnSpec
	}{
		{"hash", hashSpec},
		{"hash in a case", TransformationColumnSpec{Name: "h", Type: "case",
			CaseExpr: []CaseExpression{}, ElseExpr: []*TransformationColumnSpec{&hashSpec}}},
	} {
		spec := &TransformationSpec{Type: "map_record", NewRecord: true,
			Columns: []TransformationColumnSpec{tc.col}}
		pipe, errCh := newMapRecordWithErrorChannel(t, spec, []string{"h"})
		out := make(chan []any, 10)
		pipe.outputCh.Channel = out
		msgs := storedMessages(t, pipe, errCh, []any{"k1"}, []any{"k1", "v"})
		checkMessages(t, msgs,
			"map_record: hash: no key column key2 (position 1) in a record of length 1; read as null")
		if n := len(out); n != 2 {
			t.Fatalf("%s: %d records out, want 2", tc.name, n)
		}
		if got := (<-out)[0]; fmt.Sprint(got) != fmt.Sprint(*EvalHash(nil, 0)) {
			t.Errorf("%s: the short record's hash %v, want the hash of a null", tc.name, got)
		}
		<-out
	}
}
