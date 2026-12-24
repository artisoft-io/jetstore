package workspace

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
)

// compositeLookup is a lookup keyed on two columns, with the rows of csv.
func compositeLookup(t *testing.T, csv string) (wsDir string, tables []*rete.LookupTableNode) {
	t.Helper()
	wsDir = t.TempDir()
	writeFile(t, wsDir, "lookups/fee.csv", csv)
	return wsDir, []*rete.LookupTableNode{{
		Name:    "acme:FeeLookup",
		CsvFile: "lookups/fee.csv",
		Key:     []string{"A", "B"},
		Columns: []rete.LookupTableColumn{{Name: "FEE", Type: "double"}},
	}}
}

// A composite key's columns are joined with no separator, so ["1","23"] and
// ["12","3"] make one key. The build refuses it, naming the table and both
// keys with their rows, rather than serving the two as one key.
func TestACompositeKeyCollisionStopsTheBuild(t *testing.T) {
	wsDir, tables := compositeLookup(t, "A,B,FEE\n1,23,10\n7,7,30\n12,3,20\n")
	dbPath := filepath.Join(wsDir, "lookup.db")
	err := packageLookupTables(tables, wsDir, dbPath, "", "v", nil)
	if err == nil {
		t.Fatal("the build accepted two composite keys that join to one lookup key")
	}
	for _, want := range []string{"acme:FeeLookup", `["1","23"]`, "row 2", `["12","3"]`, "row 4", `"123"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not name %s: %v", want, err)
		}
	}
}

// What is not a collision builds as before: a key repeated on several rows,
// which a lookup returning several rows has, shares one __key__, and the
// jets:key is the columns joined with no separator, as the engine computes it.
func TestARepeatedCompositeKeyIsNotACollision(t *testing.T) {
	wsDir, tables := compositeLookup(t, "A,B,FEE\n1,23,10\n1,23,11\n12,4,20\n")
	dbPath := filepath.Join(wsDir, "lookup.db")
	if err := packageLookupTables(tables, wsDir, dbPath, "", "v", nil); err != nil {
		t.Fatalf("the build refused distinct keys: %v", err)
	}
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT __key__, "jets:key" FROM "acme:FeeLookup" ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var k int
		var jk string
		if err := rows.Scan(&k, &jk); err != nil {
			t.Fatal(err)
		}
		got = append(got, jk+"="+string(rune('0'+k)))
	}
	if want := "123=1 123=1 124=2"; strings.Join(got, " ") != want {
		t.Errorf("rows %v, want %s", got, want)
	}
}
