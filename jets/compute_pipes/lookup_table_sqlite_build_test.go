package compute_pipes

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
	"github.com/artisoft-io/jetstore/jets/referencedb"
	"github.com/artisoft-io/jetstore/jets/workspace"
)

// A sqlite_lookup reads the file the workspace compile builds
// (workspace.BuildReferenceDatabase, the builder compile_workspace -reference_db
// runs): each key's first row, by the key a lookup column transformation joins,
// with the values typed as the table declares them.
func TestSqliteLookupReadsTheBuiltReferenceDb(t *testing.T) {
	ws := t.TempDir()
	files := map[string]string{
		"lookups/edits/pairs.csv": "CODE1,CODE2,INDICATOR,RATE,NOTE,EFFECTIVE_DATE\n" +
			"ZZ001,ZZ002,1,1.5,first,2027-01-01\n" +
			"ZZ001,ZZ003,0,,NULL,2027-01-01\n" +
			"ZZ004,ZZ005,,2,\"quoted, note\",\n" +
			"ZZ001,ZZ002,9,3.25,second row of the first pair,2027-04-01\n",
		"lookups/edits/limits.csv": "CODE,LIMIT\nZZ001,2\nZZ004,1\n",
	}
	for f, content := range files {
		p := filepath.Join(ws, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tables := []*rete.LookupTableNode{
		{Name: "example:PairEdits", CsvFile: "lookups/edits/pairs.csv", Database: rete.LookupDatabaseReference,
			Key: []string{"CODE1", "CODE2"}, Columns: []rete.LookupTableColumn{
				{Name: "INDICATOR", Type: "int"}, {Name: "RATE", Type: "double"},
				{Name: "NOTE", Type: "text"}, {Name: "EFFECTIVE_DATE", Type: "date"}}},
		{Name: "example:UnitLimits", CsvFile: "lookups/edits/limits.csv", Database: rete.LookupDatabaseReference,
			Key: []string{"CODE"}, Columns: []rete.LookupTableColumn{{Name: "LIMIT", Type: "int"}}},
	}
	dbPath := filepath.Join(t.TempDir(), "jets_reference", "reference.db")
	if _, err := workspace.BuildReferenceDatabase(tables, ws, dbPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv(referencedb.EnvVar, dbPath)
	mgr := NewLookupTableManager([]*LookupSpec{
		{Key: "pairs", Type: "sqlite_lookup", Table: "example:PairEdits"},
		{Key: "limits", Type: "sqlite_lookup", Table: "example:UnitLimits", LookupValues: []string{"LIMIT"}},
	}, map[string]any{}, false)
	if err := mgr.PrepareLookupTables(nil); err != nil {
		t.Fatal(err)
	}
	pairs := mgr.LookupTableMap["pairs"]
	if pairs.Size() != 3 {
		t.Errorf("pairs: %d keys, want 3", pairs.Size())
	}
	for key, want := range map[string]string{
		"ZZ001ZZ002": "[int:1 float64:1.5 string:first string:2027-01-01]",
		"ZZ001ZZ003": "[int:0 <nil>:<nil> <nil>:<nil> string:2027-01-01]",
		"ZZ004ZZ005": "[<nil>:<nil> float64:2 string:quoted, note string:]", // an empty date is '', as in lookup.db
		"ZZ009ZZ002": "no row",
	} {
		row, err := pairs.Lookup(&key)
		got := "no row"
		if row != nil {
			got = "["
			for i, v := range *row {
				if i > 0 {
					got += " "
				}
				got += fmt.Sprintf("%T:%v", v, v)
			}
			got += "]"
		}
		if err != nil || got != want {
			t.Errorf("%s: %s (%v), want %s", key, got, err, want)
		}
	}
	key := "ZZ004"
	if row, err := mgr.LookupTableMap["limits"].Lookup(&key); err != nil || row == nil || (*row)[0] != 1 {
		t.Errorf("limit of %s: %v, %v", key, row, err)
	}
}
