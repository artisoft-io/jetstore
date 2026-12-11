package workspace

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
	"github.com/artisoft-io/jetstore/jets/referencedb"
)

// Synthetic pair edits: a composite key, a repeated key (two rows for one
// pair), an empty integer, a missing date, a bool and a NULL text.
const pairsCsv = "CODE1,CODE2,INDICATOR,RATE,ACTIVE,NOTE,EFFECTIVE_DATE\n" +
	"ZZ001,ZZ002,1,1.5,yes,first,2027-01-01\n" +
	"ZZ001,ZZ003,0,,no,NULL,2027-01-01\n" +
	"ZZ004,ZZ005,,2,,\"quoted, note\",\n" +
	"ZZ001,ZZ002,9,3.25,Y,second row of the first pair,2027-04-01\n"

const providersCsv = "ID,NAME\nP1,First provider\nP2,Second provider\n"

func pairColumns() []rete.LookupTableColumn {
	return []rete.LookupTableColumn{
		{Name: "INDICATOR", Type: "int"},
		{Name: "RATE", Type: "double"},
		{Name: "ACTIVE", Type: "bool"},
		{Name: "NOTE", Type: "text"},
		{Name: "EFFECTIVE_DATE", Type: "date"},
		// declared and absent from the file: '' in every row, as lookup.db has it
		{Name: "ABSENT", Type: "text"},
	}
}

func pairsEntry() overlayEntryYaml {
	return overlayEntryYaml{id: "pair_edits", standin: "true", version: `"synthetic-1"`, retrieved: "2026-12-08",
		sha: sha256Hex(pairsCsv), rows: "4"}
}

// referenceFixture declares two reference tables, one client-supplied and
// pinned, and an ordinary lookup reading the same file as the first, so the two
// databases can be compared row for row.
func referenceFixture(t *testing.T) (string, []*rete.LookupTableNode) {
	t.Helper()
	ws := t.TempDir()
	writeFile(t, ws, "lookups/pair_edits/pairs.csv", pairsCsv)
	writeFile(t, ws, "lookups/providers/providers.csv", providersCsv)
	writeManifest(t, ws, pairsEntry())
	tables := []*rete.LookupTableNode{
		{Name: "example:PairEditLookup", CsvFile: "lookups/pair_edits/pairs.csv", ClientSupplied: "pair_edits",
			Database: rete.LookupDatabaseReference, Key: []string{"CODE1", "CODE2"}, Columns: pairColumns()},
		{Name: "example:ProviderLookup", CsvFile: "lookups/providers/providers.csv",
			Database: rete.LookupDatabaseReference, Key: []string{"ID"},
			Columns: []rete.LookupTableColumn{{Name: "NAME", Type: "text"}}},
		{Name: "example:PairEditInLookupDb", CsvFile: "lookups/pair_edits/pairs.csv", ClientSupplied: "pair_edits",
			Key: []string{"CODE1", "CODE2"}, Columns: pairColumns()},
	}
	return ws, tables
}

func openRO(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", referencedb.URI(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// tableRows reads every row of a lookup table with its rowid, in rowid order,
// each value printed with its SQLite type.
func tableRows(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.Query(fmt.Sprintf(`SELECT _rowid_, * FROM %s ORDER BY _rowid_`, sqliteIdent(table)))
	if err != nil {
		t.Fatalf("%s: %v", table, err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for i, v := range vals {
			fmt.Fprintf(&b, "%s=%T:%v ", cols[i], v, v)
		}
		out = append(out, b.String())
	}
	return out
}

func TestReferenceDbBuildsInLookupDbLayout(t *testing.T) {
	ws, tables := referenceFixture(t)
	dbPath := filepath.Join(t.TempDir(), "jets_reference", "reference.db")
	res, err := ensureReferenceDb(tables, ws, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Declared, []string{"example:PairEditLookup", "example:ProviderLookup"}) || res.Path != dbPath {
		t.Fatalf("result: %+v", res)
	}
	assertContains(t, res.String(), "Reference database built at "+dbPath, "2 table(s), 6 row(s)",
		"example:PairEditLookup: 4 row(s), 3 distinct key(s), from lookups/pair_edits/pairs.csv")

	// lookup.db from the same declarations holds the ordinary lookup only.
	lookupDb := filepath.Join(ws, "lookup.db")
	if _, err := ensureLookupDb(tables, ws, lookupDb); err != nil {
		t.Fatal(err)
	}
	ldb := openRO(t, lookupDb)
	var n int
	if err := ldb.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name LIKE 'example:%'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("lookup.db holds %d example tables (%v), want the ordinary one only", n, err)
	}

	// The reference table's rows are lookup.db's, row for row and type for type.
	rdb := openRO(t, dbPath)
	got := tableRows(t, rdb, "example:PairEditLookup")
	want := tableRows(t, ldb, "example:PairEditInLookupDb")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("reference rows:\n%s\nlookup.db rows:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(got) != 4 || !strings.Contains(got[3], "__key__=int64:1 jets:key=string:ZZ001ZZ002") {
		t.Errorf("rows: %v", got)
	}
	// Both indexes, under lookup.db's names.
	for _, idx := range []string{"example:PairEditLookup_idx", "example:PairEditLookup_key_idx"} {
		if err := rdb.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE type = 'index' AND name = ?`, idx).Scan(&n); err != nil || n != 1 {
			t.Errorf("index %s: %d, %v", idx, n, err)
		}
	}
	// Its records: the tables, the manifest entry, the format.
	var sha string
	var rows, keys int64
	if err := rdb.QueryRow(`SELECT sha256, row_count, distinct_keys FROM "__jets_reference_tables__" WHERE lookup_name = 'example:ProviderLookup'`).
		Scan(&sha, &rows, &keys); err != nil || sha != sha256Hex(providersCsv) || rows != 2 || keys != 2 {
		t.Errorf("provider record: %s %d %d %v", sha, rows, keys, err)
	}
	recs := readClientLookupRecords(t, dbPath)
	if len(recs) != 1 || recs[0].LookupName != "example:PairEditLookup" || !recs[0].Standin || recs[0].Version != "synthetic-1" {
		t.Errorf("client records: %+v", recs)
	}
	var version string
	if err := rdb.QueryRow(`SELECT value FROM "__jets_reference_db_meta__" WHERE key = 'format_version'`).Scan(&version); err != nil || version != "1" {
		t.Errorf("format version %q, %v", version, err)
	}
	// Nothing beside it: no journal, no build file.
	entries, _ := os.ReadDir(filepath.Dir(dbPath))
	if len(entries) != 1 {
		t.Errorf("files beside the reference database: %v", entries)
	}
}

// Without a path the compile reads none of the reference tables' files, so a
// compile at run time never needs them; and with no reference table declared,
// a path builds nothing.
func TestReferenceDbNotBuiltWithoutAPath(t *testing.T) {
	ws, tables := referenceFixture(t)
	if err := os.RemoveAll(filepath.Join(ws, "lookups", "providers")); err != nil {
		t.Fatal(err)
	}
	res, err := ensureReferenceDb(tables, ws, "")
	if err != nil || res.Path != "" || len(res.Declared) != 2 {
		t.Fatalf("%+v, %v", res, err)
	}
	assertContains(t, res.String(), "2 reference table(s) recorded in workspace.db, not packaged into lookup.db",
		"compile_workspace -reference_db")

	dbPath := filepath.Join(t.TempDir(), "reference.db")
	res, err = ensureReferenceDb(tables[2:], ws, dbPath)
	if err != nil || res.String() != "" {
		t.Fatalf("%q, %v", res.String(), err)
	}
	if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a workspace with no reference table wrote %s: %v", dbPath, err)
	}
}

// Every absent file is named in one refusal: the client-supplied table's with
// the manifest entry it is owed, the other's with the path looked in. Nothing
// is left at the path.
func TestReferenceDbRefusesAbsentFiles(t *testing.T) {
	ws, tables := referenceFixture(t)
	for _, f := range []string{"lookups/pair_edits/pairs.csv", "lookups/providers/providers.csv", lookupOverlayManifestPath} {
		if err := os.Remove(filepath.Join(ws, f)); err != nil {
			t.Fatal(err)
		}
	}
	dbPath := filepath.Join(t.TempDir(), "reference.db")
	_, err := ensureReferenceDb(tables, ws, dbPath)
	var rerr *ReferenceDbError
	if !errors.As(err, &rerr) {
		t.Fatalf("want a *ReferenceDbError, got %v", err)
	}
	var cerr *ClientLookupError
	if !errors.As(err, &cerr) || !reflect.DeepEqual(cerr.Absent(), []string{"example:PairEditLookup"}) {
		t.Errorf("client refusal: %v", cerr)
	}
	assertContains(t, err.Error(), "reference database refused, 2 problem(s)",
		"reference table example:ProviderLookup: the file is absent: lookups/providers/providers.csv",
		"lookup example:PairEditLookup, manifest entry \"pair_edits\": the file is absent", "- id: pair_edits")
	if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused build left %s: %v", dbPath, err)
	}
	if _, err := os.Stat(dbPath + ".building"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused build left its build file: %v", err)
	}
}

// A cell lookup.db's packager refuses stops the build too, naming where.
func TestReferenceDbRefusesABadCell(t *testing.T) {
	ws, tables := referenceFixture(t)
	writeFile(t, ws, "lookups/providers/providers.csv", "ID,NAME\nP1,x\n")
	tables[1].Columns = append(tables[1].Columns, rete.LookupTableColumn{Name: "ID", Type: "int"})
	dbPath := filepath.Join(t.TempDir(), "reference.db")
	_, err := ensureReferenceDb(tables, ws, dbPath)
	if err == nil {
		t.Fatal("want a refusal")
	}
	assertContains(t, err.Error(), "lookup table example:ProviderLookup", "row 2, column ID", `"P1" is not an integer`)
	if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused build left %s: %v", dbPath, err)
	}
}

// A file with a header and no record builds an empty table, as lookup.db packages
// one since the header-only fix: the build passes, the record says 0 rows and 0
// keys, and a reader finds no row.
func TestReferenceDbBuildsAHeaderOnlyFileEmpty(t *testing.T) {
	ws, tables := referenceFixture(t)
	writeFile(t, ws, "lookups/providers/providers.csv", "ID,NAME\n")
	dbPath := filepath.Join(t.TempDir(), "reference.db")
	res, err := ensureReferenceDb(tables, ws, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, res.String(), "example:ProviderLookup: 0 row(s), 0 distinct key(s)")
	db := openRO(t, dbPath)
	if rows := tableRows(t, db, "example:ProviderLookup"); len(rows) != 0 {
		t.Errorf("rows of a header-only file: %v", rows)
	}
	var maxKey int64
	if err := db.QueryRow(`SELECT COALESCE(MAX(__key__), 0) FROM "example:ProviderLookup"`).Scan(&maxKey); err != nil || maxKey != 0 {
		t.Errorf("max __key__ %d, %v", maxKey, err)
	}
}

func TestReferenceCellIsLookupDbs(t *testing.T) {
	for _, c := range []struct {
		val, typ string
		want     any
	}{
		{"12", "int", int64(12)}, {" 12 ", "long", int64(12)}, {"", "int", nil}, {"1.5", "double", 1.5},
		{"1e3", "double", 1000.0}, {"", "double", nil}, {"yes", "bool", int64(1)}, {"N", "bool", int64(0)},
		{"", "bool", nil}, {"NULL", "text", nil}, {"null", "date", nil}, {"", "text", ""}, {"abc", "resource", "abc"},
		{"NULL", "int", nil}, {" null ", "long", nil}, {"Null", "double", nil}, {"NULL", "bool", nil},
	} {
		got, err := referenceCell(c.val, c.typ)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("referenceCell(%q, %s) = %#v, %v; want %#v", c.val, c.typ, got, err, c.want)
		}
	}
	for _, c := range [][2]string{{"1e5", "int"}, {"abc", "double"}, {"maybe", "bool"}, {"NULLS", "int"}, {"NIL", "bool"}} {
		if _, err := referenceCell(c[0], c[1]); err == nil {
			t.Errorf("referenceCell(%q, %s) must fail", c[0], c[1])
		}
	}
}

// The text NULL, in any case and trimmed, is null in a number or bool column of
// either packager, as an empty cell is and as NULL already was in a text
// column, so a file that writes NULL for a missing value needs no column
// declared as text. Until 2026-12-10 both packagers stopped the build on it.
func TestReferenceAndLookupDbReadNullTextAsNull(t *testing.T) {
	ws := t.TempDir()
	writeFile(t, ws, "lookups/nulls/nulls.csv", "CODE,COUNT,RATE,ACTIVE,NOTE\n"+
		"A1,NULL,null,NULL,NULL\n"+
		"A2, Null ,NULL,null,null\n"+
		"A3,7,2.5,yes,kept\n")
	cols := []rete.LookupTableColumn{
		{Name: "COUNT", Type: "int"}, {Name: "RATE", Type: "double"},
		{Name: "ACTIVE", Type: "bool"}, {Name: "NOTE", Type: "text"},
	}
	tables := []*rete.LookupTableNode{
		{Name: "example:NullsReference", CsvFile: "lookups/nulls/nulls.csv",
			Database: rete.LookupDatabaseReference, Key: []string{"CODE"}, Columns: cols},
		{Name: "example:NullsInLookupDb", CsvFile: "lookups/nulls/nulls.csv", Key: []string{"CODE"}, Columns: cols},
	}
	dbPath := filepath.Join(t.TempDir(), "reference.db")
	if _, err := ensureReferenceDb(tables, ws, dbPath); err != nil {
		t.Fatalf("reference database: %v", err)
	}
	lookupDb := filepath.Join(ws, "lookup.db")
	if _, err := ensureLookupDb(tables, ws, lookupDb); err != nil {
		t.Fatalf("lookup.db: %v", err)
	}
	got := tableRows(t, openRO(t, dbPath), "example:NullsReference")
	want := tableRows(t, openRO(t, lookupDb), "example:NullsInLookupDb")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("reference rows:\n%s\nlookup.db rows:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(got) != 3 {
		t.Fatalf("rows: %v", got)
	}
	for _, row := range got[:2] {
		assertContains(t, row, "COUNT=<nil>:<nil>", "RATE=<nil>:<nil>", "ACTIVE=<nil>:<nil>", "NOTE=<nil>:<nil>")
	}
	assertContains(t, got[2], "COUNT=int64:7", "RATE=float64:2.5", "ACTIVE=int64:1", "NOTE=string:kept")
}

// The files only the reference database reads, for the image build to leave out
// of the compute-pipes images: each built table's file once, sorted, not one an
// ordinary lookup also reads, never a path outside the workspace, and nothing
// when no reference database was built.
func TestReferenceSources(t *testing.T) {
	ws := t.TempDir()
	tables := []*rete.LookupTableNode{
		{Name: "example:B", CsvFile: "lookups/b/b.csv", Database: rete.LookupDatabaseReference},
		{Name: "example:A", CsvFile: "./lookups/a.csv", Database: rete.LookupDatabaseReference},
		{Name: "example:A2", CsvFile: "lookups/a.csv", Database: rete.LookupDatabaseReference},
		{Name: "example:Shared", CsvFile: "lookups/shared.csv", Database: rete.LookupDatabaseReference},
		{Name: "example:Ordinary", CsvFile: "lookups/shared.csv"},
		{Name: "example:Outside", CsvFile: "../elsewhere/x.csv", Database: rete.LookupDatabaseReference},
	}
	res := ReferenceDbResult{Path: filepath.Join(ws, "reference.db")}
	for _, tbl := range tables {
		if tbl.IsReference() {
			res.Tables = append(res.Tables, ReferenceTableRecord{LookupName: tbl.Name, CsvFile: tbl.CsvFile})
		}
	}
	got := referenceSources(tables, ws, res)
	if want := []string{"lookups/a.csv", "lookups/b/b.csv"}; !reflect.DeepEqual(got, want) {
		t.Errorf("referenceSources = %q, want %q", got, want)
	}
	if got := referenceSources(tables, ws, ReferenceDbResult{Tables: res.Tables}); got != nil {
		t.Errorf("no reference database built, yet sources %q", got)
	}
	listPath := filepath.Join(t.TempDir(), "jets_build", "reference_sources.txt")
	if err := writeReferenceSources(listPath, got); err != nil {
		t.Fatal(err)
	}
	if b := readBytes(t, listPath); string(b) != "lookups/a.csv\nlookups/b/b.csv\n" {
		t.Errorf("list file %q", b)
	}
	if err := writeReferenceSources(listPath, nil); err != nil {
		t.Fatal(err)
	}
	if b := readBytes(t, listPath); len(b) != 0 {
		t.Errorf("empty list file %q", b)
	}
}
