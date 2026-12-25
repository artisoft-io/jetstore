package compute_pipes

import (
	"database/sql"
	"testing"
)

// Tests for input_column and row_jets_key on map_record's error rows.

type mapRecordKeyCase struct {
	name string
	// in and out are the channels' columns, className the output's class
	in, out   []string
	className string
	inPlace   bool
	onError   string
	columns   []TransformationColumnSpec
	record    []any
	// wantColumn and wantKey are the row's columns, "" for null; the key
	// "<hash>" is the row hash of the record
	wantColumn, wantKey string
	// wantOutput is whether the record goes on
	wantOutput bool
	wantErr    bool
}

func columnPositions(columns []string) *map[string]int {
	m := make(map[string]int, len(columns))
	for i, c := range columns {
		m[c] = i
	}
	return &m
}

func TestMapRecordErrorRowNamesItsColumnAndRecord(t *testing.T) {
	cast := func(name, expr string) TransformationColumnSpec {
		return mapColumnSpec(name, expr, &MapExpression{RdfType: "double"})
	}
	text := func(name, expr string) TransformationColumnSpec {
		return mapColumnSpec(name, expr, &MapExpression{RdfType: "text"})
	}
	raw := []string{"claim_no", "amt"}
	keyed := []string{"jets:key", "amt"}
	classed := []string{"jets:key", "rdf:type", "hc:amount"}
	noExpr := ""
	cases := []mapRecordKeyCase{
		{name: "the hash the output record is given as its key", in: raw, out: classed, className: "hc:Claim",
			columns: []TransformationColumnSpec{cast("hc:amount", "amt")},
			record:  []any{"c1", "abc"}, wantColumn: "amt", wantKey: "<hash>", wantOutput: true},
		{name: "a key mapped by a later column", in: raw, out: classed, className: "hc:Claim",
			columns: []TransformationColumnSpec{cast("hc:amount", "amt"), text("jets:key", "claim_no")},
			record:  []any{"c1", "abc"}, wantColumn: "amt", wantKey: "c1", wantOutput: true},
		{name: "a dropped record has the key it would have had", in: raw, out: classed, className: "hc:Claim",
			onError: OnErrorDrop,
			columns: []TransformationColumnSpec{cast("hc:amount", "amt"), text("jets:key", "claim_no")},
			record:  []any{"c1", "abc"}, wantColumn: "amt", wantKey: "c1"},
		{name: "on_error fail stops before the key is mapped", in: raw, out: classed, className: "hc:Claim",
			onError: OnErrorFail,
			columns: []TransformationColumnSpec{cast("hc:amount", "amt"), text("jets:key", "claim_no")},
			record:  []any{"c1", "abc"}, wantColumn: "amt", wantErr: true},
		{name: "on_error fail after the key is mapped", in: raw, out: classed, className: "hc:Claim",
			onError: OnErrorFail,
			columns: []TransformationColumnSpec{text("jets:key", "claim_no"), cast("hc:amount", "amt")},
			record:  []any{"c1", "abc"}, wantColumn: "amt", wantKey: "c1", wantErr: true},
		{name: "the input's key when the output has none", in: keyed, out: []string{"hc:amount"},
			columns: []TransformationColumnSpec{cast("hc:amount", "amt")},
			record:  []any{"k7", "abc"}, wantColumn: "amt", wantKey: "k7", wantOutput: true},
		{name: "the record's key in place", in: keyed, out: keyed, inPlace: true,
			columns: []TransformationColumnSpec{cast("amt", "amt")},
			record:  []any{"k7", "abc"}, wantColumn: "amt", wantKey: "k7", wantOutput: true},
		{name: "no key", in: raw, out: []string{"hc:amount"},
			columns: []TransformationColumnSpec{cast("hc:amount", "amt")},
			record:  []any{"c1", "abc"}, wantColumn: "amt", wantOutput: true},
		{name: "an err_msg names its input column", in: raw, out: []string{"hc:amount"},
			columns: []TransformationColumnSpec{mapColumnSpec("hc:amount", "amt", &MapExpression{RdfType: "double", ErrMsg: "required"})},
			record:  []any{"c1", nil}, wantColumn: "amt", wantOutput: true},
		{name: "a map with no input column", in: raw, out: []string{"hc:amount"},
			columns: []TransformationColumnSpec{{Name: "hc:amount", Type: "map", Expr: &noExpr,
				MapExpr: &MapExpression{RdfType: "double", ErrMsg: "required"}}},
			record: []any{"c1", nil}, wantOutput: true},
		{name: "a map column in a case", in: raw, out: []string{"hc:amount"},
			columns: []TransformationColumnSpec{{Name: "hc:amount", Type: "case", CaseExpr: []CaseExpression{},
				ElseExpr: []*TransformationColumnSpec{new(mapColumnSpec("hc:amount", "amt",
					&MapExpression{RdfType: "double", ErrMsg: "required"}))}}},
			record: []any{"c1", nil}, wantColumn: "amt", wantOutput: true},
		{name: "a select with a cast", in: raw, out: []string{"hc:amount"},
			columns: []TransformationColumnSpec{{Name: "hc:amount", Type: "select", Expr: new("amt"), AsRdfType: "double"}},
			record:  []any{"c1", "abc"}, wantColumn: "amt", wantOutput: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			source := &InputChannel{Name: "in", Columns: columnPositions(c.in), Config: &ChannelSpec{Name: "in", Columns: c.in}}
			out := make(chan []any, 1)
			outputCh := &OutputChannel{Name: "out", Channel: out, Columns: columnPositions(c.out),
				Config: &ChannelSpec{Name: "out", Columns: c.out, ClassName: c.className}}
			ctx := &BuilderContext{done: make(chan struct{})}
			pipe, err := ctx.NewMapRecordTransformationPipe(source, outputCh, &TransformationSpec{
				Type: "map_record", NewRecord: !c.inPlace,
				MapRecordConfig: &MapRecordSpec{OnError: c.onError}, Columns: c.columns})
			if err != nil {
				t.Fatal(err)
			}
			errCh, rows := newTestErrorChannel("process_errors.out", legacyProcessErrorColumns)
			pipe.errorOutputCh = errCh

			record := append([]any{}, c.record...)
			hash := ComputeRowHash(record, pipe.currentSourcePeriod)
			if err := pipe.Apply(&record); (err != nil) != c.wantErr {
				t.Fatalf("Apply returned %v", err)
			}
			if len(rows) != 1 {
				t.Fatalf("%d error rows, want 1", len(rows))
			}
			row := <-rows
			wantKey := c.wantKey
			if wantKey == "<hash>" {
				wantKey = hash
			}
			for column, want := range map[string]string{"input_column": c.wantColumn, "row_jets_key": wantKey} {
				got := row[(*errCh.Columns)[column]].(sql.NullString)
				if got.String != want || got.Valid != (want != "") {
					t.Errorf("%s is %+v, want %q", column, got, want)
				}
			}
			if (len(out) == 1) != c.wantOutput {
				t.Fatalf("the record went on: %v, want %v", !c.wantOutput, c.wantOutput)
			}
			// The key is the output record's own, when it has one
			if pos, ok := (*outputCh.Columns)["jets:key"]; ok && c.wantOutput {
				if record := <-out; record[pos] != wantKey {
					t.Errorf("the output record's key is %v, the error row's %q", record[pos], wantKey)
				}
			}
		})
	}
}
