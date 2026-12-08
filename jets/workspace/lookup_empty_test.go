package workspace

import (
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A lookup csv file with a header and no record packages as an empty table.
// Until 2026-12-08 the packager executed an INSERT with no row, a syntax error
// that stopped the compile.

func lookupRowCount(t *testing.T, dbPath, table string) int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM ` + sqliteIdent(table)).Scan(&n); err != nil {
		t.Fatalf("counting the rows of %s: %v", table, err)
	}
	return n
}

func TestLookupHeaderOnlyIsAnEmptyTable(t *testing.T) {
	wsDir := t.TempDir()
	writeFile(t, wsDir, "lookups/drug.csv", "CODE,NAME,MAINT\nA1,aspirin,yes\n")
	writeFile(t, wsDir, "lookups/fee.csv", "CPT,YEAR,FEE\n")
	ensure(t, newLookupTables(), wsDir)

	dbPath := filepath.Join(wsDir, "lookup.db")
	if names := tableNames(t, dbPath); !slices.Contains(names, "acme:FeeLookup") {
		t.Fatalf("lookup.db has no table acme:FeeLookup: %v", names)
	}
	if n := lookupRowCount(t, dbPath, "acme:FeeLookup"); n != 0 {
		t.Errorf("acme:FeeLookup has %d rows, want 0", n)
	}
	if n := lookupRowCount(t, dbPath, "acme:DrugLookup"); n != 1 {
		t.Errorf("acme:DrugLookup has %d rows, want 1", n)
	}
}

// The header is still checked: a key column it does not name stops the compile.
func TestLookupHeaderOnlyStillNeedsTheKeyColumns(t *testing.T) {
	wsDir := t.TempDir()
	writeFile(t, wsDir, "lookups/drug.csv", "CODE,NAME,MAINT\nA1,aspirin,yes\n")
	writeFile(t, wsDir, "lookups/fee.csv", "CPT,FEE\n")
	_, err := ensureLookupDb(newLookupTables(), wsDir, filepath.Join(wsDir, "lookup.db"))
	if err == nil || !strings.Contains(err.Error(), "key column YEAR not found") {
		t.Fatalf("want the missing key column named, got %v", err)
	}
}

// A client-supplied lookup with no record pins row_count 0 and compiles.
func TestClientLookupHeaderOnlyCompiles(t *testing.T) {
	const emptyRates = "CODE,RATE\n"
	wsDir := clientFixture(t)
	writeFile(t, wsDir, "lookups/example_rates/rates.csv", emptyRates)
	rates := ratesEntry()
	rates.sha, rates.rows = sha256Hex(emptyRates), "0"
	writeManifest(t, wsDir, codesEntry(), rates)
	ensure(t, clientLookupTables(), wsDir)

	dbPath := filepath.Join(wsDir, "lookup.db")
	if n := lookupRowCount(t, dbPath, "example:RateLookup"); n != 0 {
		t.Errorf("example:RateLookup has %d rows, want 0", n)
	}
	for _, r := range readClientLookupRecords(t, dbPath) {
		if r.LookupName == "example:RateLookup" && r.RowCount != 0 {
			t.Errorf("recorded row_count %d, want 0", r.RowCount)
		}
	}
}
