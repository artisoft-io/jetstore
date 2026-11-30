package datatable

// InsertRawRows answers a malformed request 400: it is the caller's error.
// Until release 4.1.26 a request row without raw_rows or user_email, or with
// raw_rows that is not text, was answered 500, and a request with no table
// panicked the handler. Each is refused before the database is read, so this
// test needs none.

import (
	"net/http"
	"testing"
)

func TestInsertRawRowsRefusesAMalformedRequestAs400(t *testing.T) {
	table := []FromClause{{Schema: "jetsapi", Table: "raw_rows/process_mapping"}}
	for _, c := range []struct {
		name string
		from []FromClause
		row  map[string]any
	}{
		{"no table", nil, map[string]any{"raw_rows": "a,b\n1,2\n", "user_email": "u@test"}},
		{"no raw_rows", table, map[string]any{"user_email": "u@test"}},
		{"no user_email", table, map[string]any{"raw_rows": "a,b\n1,2\n"}},
		{"raw_rows a number", table, map[string]any{"raw_rows": 12.0, "user_email": "u@test"}},
		{"raw_rows a list", table, map[string]any{"raw_rows": []any{"a,b"}, "user_email": "u@test"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := &DataTableContext{}
			code, err, panicked := func() (code int, err error, panicked any) {
				defer func() { panicked = recover() }()
				_, code, err = ctx.InsertRawRows(&DataTableAction{
					Action:      "insert_raw_rows",
					FromClauses: c.from,
					Data:        []map[string]any{c.row},
				}, "")
				return
			}()
			if panicked != nil {
				t.Fatalf("the handler panicked: %v", panicked)
			}
			if code != http.StatusBadRequest || err == nil {
				t.Errorf("answered %d, %v; want 400 and an error", code, err)
			}
		})
	}
}
