package compute_pipes

import (
	"database/sql"
	"strings"
	"testing"
)

func mappingRow(property, inputColumn, function, defaultValue string) InputMappingExpr {
	ns := func(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }
	return InputMappingExpr{
		DataProperty:          property,
		InputColumn:           ns(inputColumn),
		CleansingFunctionName: ns(function),
		DefaultValue:          ns(defaultValue),
	}
}

// A window column is filled by a mapping row naming an input column, a
// cleansing function or a default, or by a column transformation of the step;
// a column filled by none of them is refused, and the message says which case
// it is.
func TestRetainWindowColumnFilled(t *testing.T) {
	selectDos := []TransformationColumnSpec{{Name: "dos", Type: "select", Expr: new("dos")}}
	cases := []struct {
		name    string
		table   string
		mapping []InputMappingExpr
		columns []TransformationColumnSpec
		refused string
	}{
		{name: "mapped from an input column", table: "t",
			mapping: []InputMappingExpr{mappingRow("dos", "DOS", "", "")}},
		{name: "mapped by a cleansing function", table: "t",
			mapping: []InputMappingExpr{mappingRow("dos", "", "trim", "")}},
		{name: "mapped to a default", table: "t",
			mapping: []InputMappingExpr{mappingRow("dos", "", "", "2026-01-01")}},
		{name: "a column transformation", table: "t",
			mapping: []InputMappingExpr{mappingRow("dos", "", "", "")}, columns: selectDos},
		{name: "a column transformation and no mapping table", columns: selectDos},
		{name: "a mapping row with nothing in it", table: "t",
			mapping: []InputMappingExpr{mappingRow("other", "DOS", "", ""), mappingRow("dos", "", "", "")},
			refused: "is mapped in mapping table 't' with no input column"},
		{name: "a blank input column", table: "t",
			mapping: []InputMappingExpr{mappingRow("dos", "  ", "", "")},
			refused: "is mapped in mapping table 't' with no input column"},
		{name: "no mapping row", table: "t",
			mapping: []InputMappingExpr{mappingRow("other", "DOS", "", "")},
			refused: "has no row in mapping table 't'"},
		{name: "no mapping table and no column transformation",
			refused: "is filled by no column transformation of the step"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkRetainWindowColumnFilled("dos", c.table, c.mapping, c.columns)
			switch {
			case c.refused == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case c.refused != "" && err == nil:
				t.Fatal("accepted, want refused")
			case c.refused != "" && !strings.Contains(err.Error(), c.refused):
				t.Fatalf("message %q does not say %q", err, c.refused)
			}
			if err != nil && !strings.Contains(err.Error(), "every record would be dropped as having no date") {
				t.Fatalf("message %q does not say what the window would do", err)
			}
		})
	}
}

// The check is made when the pipeline is built, and only for a step that
// builds a new record: a step that does not starts from the input record,
// which may carry the column.
func TestRetainWindowColumnCheckedWhenBuilt(t *testing.T) {
	window := &RetainWindowSpec{Column: "dos", DaysBeforeFileDate: float64(30)}
	build := func(newRecord bool, columns []TransformationColumnSpec) error {
		spec := &TransformationSpec{Type: "map_record", NewRecord: newRecord, Columns: columns,
			MapRecordConfig: &MapRecordSpec{RetainWindow: window}}
		source := &InputChannel{Name: "in", Columns: &map[string]int{"key": 0, "dos": 1}, Config: &ChannelSpec{Name: "in"}}
		outputCh := &OutputChannel{Name: "out", Channel: make(chan []any, 1),
			Columns: &map[string]int{"key": 0, "dos": 1},
			Config:  &ChannelSpec{Name: "out", Columns: []string{"key", "dos"}}}
		ctx := &BuilderContext{done: make(chan struct{}), env: fileDateEnv("2026-03-31")}
		_, err := ctx.NewMapRecordTransformationPipe(source, outputCh, spec)
		return err
	}
	if err := build(true, nil); err == nil || !strings.Contains(err.Error(), "retain_window column 'dos'") {
		t.Fatalf("a new record with no column transformation for the window column: got %v, want refused", err)
	}
	if err := build(true, []TransformationColumnSpec{{Name: "dos", Type: "select", Expr: new("dos")}}); err != nil {
		t.Fatalf("a new record whose window column is selected: %v", err)
	}
	if err := build(false, nil); err != nil {
		t.Fatalf("a step that starts from the input record: %v", err)
	}
}
