package workspace

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// A lookup's integer and double columns: an empty or blank cell packages as
// NULL, which the engine serves as rdf null, as an empty bool cell does. Until
// 2026-11-30 the cell was written into the insert unquoted, so an empty one
// left a bare ",," and stopped the compile with a syntax error.
func TestLookupNumericColumnEmptyIsNull(t *testing.T) {
	wsDir := t.TempDir()
	writeFile(t, wsDir, "lookups/drug.csv", "CODE,NAME,MAINT\nA1,aspirin,yes\n")
	writeFile(t, wsDir, "lookups/fee.csv", "CPT,YEAR,FEE\n99213,2015,73.97\n99214,2015,\n99215,2015,  \n99216,2015,-1.5e2\n")
	ensure(t, newLookupTables(), wsDir)

	db, err := sql.Open("sqlite", "file:"+filepath.Join(wsDir, "lookup.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var table string
	for _, name := range tableNames(t, filepath.Join(wsDir, "lookup.db")) {
		if strings.Contains(name, "Fee") {
			table = name
		}
	}
	if table == "" {
		t.Fatal("no fee lookup table in lookup.db")
	}
	rows, err := db.Query(`SELECT "jets:key", "FEE", typeof("FEE") FROM "` + table + `" ORDER BY _rowid_`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type cell struct {
		fee   sql.NullFloat64
		sqlTy string
	}
	got := map[string]cell{}
	for rows.Next() {
		var key string
		var c cell
		if err := rows.Scan(&key, &c.fee, &c.sqlTy); err != nil {
			t.Fatal(err)
		}
		got[key] = c
	}
	want := map[string]cell{
		"992132015": {sql.NullFloat64{Float64: 73.97, Valid: true}, "real"},
		"992142015": {sql.NullFloat64{}, "null"},
		"992152015": {sql.NullFloat64{}, "null"},
		"992162015": {sql.NullFloat64{Float64: -150, Valid: true}, "real"},
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("FEE for %s = %+v, want %+v (all: %+v)", k, got[k], v, got)
		}
	}
}

// Anything in a numeric cell that is not a number stops the compile, naming the
// table, the row and the column, rather than going into the insert as it is.
func TestLookupNumericColumnRefusesOtherValues(t *testing.T) {
	for _, tc := range []struct{ name, fee, says string }{
		{"text", "abc", `"abc" is not a finite number`},
		{"nan", "NaN", `"NaN" is not a finite number`},
		{"inf", "Inf", `"Inf" is not a finite number`},
		{"hex", "0x1p-2", `"0x1p-2" is not a finite number`},
		{"expression", "1);DROP TABLE x;--", `is not a finite number`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wsDir := t.TempDir()
			writeFile(t, wsDir, "lookups/drug.csv", "CODE,NAME,MAINT\nA1,aspirin,yes\n")
			writeFile(t, wsDir, "lookups/fee.csv", "CPT,YEAR,FEE\n99213,2015,73.97\n99214,2015,\""+tc.fee+"\"\n")
			_, err := ensureLookupDb(newLookupTables(), wsDir, filepath.Join(wsDir, "lookup.db"))
			if err == nil {
				t.Fatalf("a double cell reading %q packaged; want an error", tc.fee)
			}
			for _, part := range []string{"acme:FeeLookup", "row 3", "column FEE", tc.says} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not name %s", err, part)
				}
			}
		})
	}
}

func TestNumericLookupCell(t *testing.T) {
	for _, tc := range []struct {
		val, colType, want string
		ok                 bool
	}{
		{"", "int", "NULL", true},
		{" \t", "double", "NULL", true},
		{"NULL", "int", "NULL", true},
		{"null", "double", "NULL", true},
		{" Null ", "long", "NULL", true},
		{"NULLS", "int", "", false},
		{"42", "int", "42", true},
		{" -7 ", "long", "-7", true},
		{"+3", "int", "+3", true},
		{"0.083330", "double", "0.083330", true},
		{"1e5", "double", "1e5", true},
		{".5", "double", ".5", true},
		{"1.5", "int", "", false},
		{"1e5", "int", "", false},
		{"0x1F", "int", "", false},
		{"99999999999999999999", "int", "", false},
		{"1_000", "double", "", false},
		{"abc", "int", "", false},
	} {
		got, err := numericLookupCell(tc.val, tc.colType)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("numericLookupCell(%q, %s) = %q, %v; want %q, ok=%v", tc.val, tc.colType, got, err, tc.want, tc.ok)
		}
	}
}
