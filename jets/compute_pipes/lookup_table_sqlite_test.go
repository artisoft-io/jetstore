package compute_pipes

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/artisoft-io/jetstore/jets/referencedb"
)

// writeTestReferenceDb writes a reference database in lookup.db's layout, as
// jets/workspace builds it (whose tests hold the builder to lookup.db), with one
// table of synthetic pair edits: a composite key, a key with two rows, a NULL
// and a key with no value columns' data.
func writeTestReferenceDb(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "jets_reference #1", "reference.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		`CREATE TABLE "example:PairEdits" (__key__ INTEGER, "jets:key" TEXT NOT NULL,
			"INDICATOR" INTEGER, "RATE" REAL, "NOTE" TEXT)`,
		`INSERT INTO "example:PairEdits" VALUES
			(1, 'ZZ001ZZ002', 1, 1.5, 'first'),
			(2, 'ZZ001ZZ003', 0, NULL, NULL),
			(1, 'ZZ001ZZ002', 9, 3.25, 'second row of the first pair'),
			(3, 'ZZ004ZZ005', NULL, 2.0, 'quoted, note')`,
		`CREATE INDEX "example:PairEdits_idx" ON "example:PairEdits" ("jets:key")`,
		`CREATE INDEX "example:PairEdits_key_idx" ON "example:PairEdits" (__key__)`,
		// a header-only file builds an empty table
		`CREATE TABLE "example:Empty" (__key__ INTEGER, "jets:key" TEXT NOT NULL, "NAME" TEXT)`,
		`CREATE TABLE "__jets_reference_db_meta__" (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func prepareSqliteLookups(t *testing.T, specs ...*LookupSpec) (*LookupTableManager, error) {
	t.Helper()
	mgr := NewLookupTableManager(specs, map[string]any{}, false)
	return mgr, mgr.PrepareLookupTables(nil)
}

func TestSqliteLookupReadsKeysInPlace(t *testing.T) {
	path := writeTestReferenceDb(t)
	t.Setenv(referencedb.EnvVar, path)
	mgr, err := prepareSqliteLookups(t,
		&LookupSpec{Key: "edits", Type: "sqlite_lookup", Table: "example:PairEdits",
			LookupValues: []string{"NOTE", "INDICATOR"}},
		&LookupSpec{Key: "all_values", Type: "sqlite_lookup", Table: "example:PairEdits"},
		&LookupSpec{Key: "empty", Type: "sqlite_lookup", Table: "example:Empty"})
	if err != nil {
		t.Fatal(err)
	}
	tbl := mgr.LookupTableMap["edits"]
	if tbl.Size() != 3 || tbl.IsEmptyTable() || !reflect.DeepEqual(tbl.ColumnMap(), map[string]int{"NOTE": 0, "INDICATOR": 1}) {
		t.Fatalf("size %d, empty %v, columns %v", tbl.Size(), tbl.IsEmptyTable(), tbl.ColumnMap())
	}
	for key, want := range map[string]*[]any{
		"ZZ001ZZ002": {"first", 1}, // the key's first row, as the rule engine's lookup reads it
		"ZZ001ZZ003": {nil, 0},
		"ZZ004ZZ005": {"quoted, note", nil},
		"ZZ001":      nil,
	} {
		got, err := tbl.Lookup(&key)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v (%v), want %v", key, got, err, want)
		}
	}
	key := "ZZ001ZZ002"
	row, _ := tbl.Lookup(&key)
	if v, err := tbl.LookupValue(row, "INDICATOR"); err != nil || v != 1 {
		t.Errorf("INDICATOR: %v, %v", v, err)
	}
	if _, err := tbl.LookupValue(row, "RATE"); err == nil {
		t.Error("a column lookup_values does not name is returned")
	}
	if _, err := tbl.Lookup(nil); err == nil {
		t.Error("a nil key is not an error")
	}

	// Without lookup_values, every value column in the table's order.
	all := mgr.LookupTableMap["all_values"]
	row, err = all.Lookup(&key)
	if err != nil || !reflect.DeepEqual(*row, []any{1, 1.5, "first"}) ||
		!reflect.DeepEqual(all.ColumnMap(), map[string]int{"INDICATOR": 0, "RATE": 1, "NOTE": 2}) {
		t.Errorf("all values: %v %v (%v)", row, all.ColumnMap(), err)
	}

	// An empty table has no key and finds no row.
	empty := mgr.LookupTableMap["empty"]
	if row, err := empty.Lookup(&key); row != nil || err != nil || empty.Size() != 0 {
		t.Errorf("empty table: %v, %v, size %d", row, err, empty.Size())
	}

	// Concurrent lookups share the handle.
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k := []string{"ZZ001ZZ002", "ZZ004ZZ005"}[i%2]
			for range 50 {
				if r, err := tbl.Lookup(&k); err != nil || r == nil {
					t.Errorf("concurrent lookup of %s: %v %v", k, r, err)
					return
				}
			}
		}()
	}
	wg.Wait()

	// Read in place: nothing is written beside the file.
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("files beside the reference database: %v", entries)
	}
}

// A lookup column transformation keys a sqlite_lookup as it keys any other:
// the key columns' values joined with nothing between them.
func TestSqliteLookupThroughAColumnTransformation(t *testing.T) {
	t.Setenv(referencedb.EnvVar, writeTestReferenceDb(t))
	mgr, err := prepareSqliteLookups(t, &LookupSpec{Key: "edits", Type: "sqlite_lookup", Table: "example:PairEdits",
		LookupValues: []string{"NOTE", "RATE"}})
	if err != nil {
		t.Fatal(err)
	}
	name := "edits"
	spec := &TransformationColumnSpec{
		Type:       "lookup",
		LookupName: &name,
		LookupKey: []LookupColumnSpec{
			{Type: "select", Expr: lkExpr("code1")},
			{Type: "select", Expr: lkExpr("code2")},
		},
		LookupValues: []LookupColumnSpec{
			{Type: "select", Expr: lkExpr("NOTE"), Name: "note"},
			{Type: "select", Expr: lkExpr("RATE"), Name: "rate"},
		},
	}
	source := &InputChannel{Name: "in", Columns: &map[string]int{"code1": 0, "code2": 1}}
	outCh := &OutputChannel{Columns: &map[string]int{"note": 0, "rate": 1}}
	ctx := &BuilderContext{lookupTableManager: mgr}
	eval, err := ctx.BuildLookupTCEvaluator(source, outCh, spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		input []any
		want  []any
	}{
		{[]any{"ZZ001", "ZZ002"}, []any{"first", 1.5}},
		{[]any{"ZZ004", "ZZ005"}, []any{"quoted, note", 2.0}},
		{[]any{"ZZ009", "ZZ002"}, []any{nil, nil}}, // no match leaves the output as it was
	} {
		out := make([]any, 2)
		if err := eval.Update(&out, &c.input); err != nil || !reflect.DeepEqual(out, c.want) {
			t.Errorf("%v: %v (%v), want %v", c.input, out, err, c.want)
		}
	}
}

func TestSqliteLookupRefusals(t *testing.T) {
	path := writeTestReferenceDb(t)
	missing := filepath.Join(t.TempDir(), "absent", "reference.db")
	for what, c := range map[string]struct {
		env  string
		spec LookupSpec
		want []string
	}{
		"no table": {path, LookupSpec{Key: "e", Type: "sqlite_lookup"},
			[]string{"lookup table e of type sqlite_lookup names no table"}},
		"a table the file does not hold": {path, LookupSpec{Key: "e", Type: "sqlite_lookup", Table: "example:Other"},
			[]string{"has no table 'example:Other'; it has 'example:Empty', 'example:PairEdits'"}},
		"a value column the table does not have": {path,
			LookupSpec{Key: "e", Type: "sqlite_lookup", Table: "example:PairEdits", LookupValues: []string{"NOTE", "MODIFIER"}},
			[]string{"lookup_values names 'MODIFIER'", "its columns are INDICATOR, RATE, NOTE"}},
		"a table that is not a reference table": {path,
			LookupSpec{Key: "e", Type: "sqlite_lookup", Table: "__jets_reference_db_meta__"},
			[]string{`is not a reference table: it has no "jets:key" column`}},
		"no reference database": {missing, LookupSpec{Key: "e", Type: "sqlite_lookup", Table: "example:PairEdits"},
			[]string{"the reference database '" + missing + "' cannot be read", "compile_workspace -reference_db", referencedb.EnvVar}},
	} {
		t.Setenv(referencedb.EnvVar, c.env)
		spec := c.spec
		_, err := prepareSqliteLookups(t, &spec)
		if err == nil {
			t.Errorf("%s: no error", what)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %v\nwant it to say %q", what, err, w)
			}
		}
	}
	if _, err := os.Stat(filepath.Dir(missing)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing reference database was created: %v", err)
	}
}

// The default path is the image's, and the variable overrides it.
func TestSqliteLookupPath(t *testing.T) {
	t.Setenv(referencedb.EnvVar, "")
	if referencedb.Path() != "/jets_reference/reference.db" {
		t.Errorf("default path %s", referencedb.Path())
	}
}
