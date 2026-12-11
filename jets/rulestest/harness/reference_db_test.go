package harness

// A rule reading a table of the reference database, end to end on the C++
// engine: a scratch workspace declares a lookup table with
// $database = "reference" beside an ordinary one over the same file, the compile
// builds reference.db (workspace.BuildReferenceDb, as compile_workspace
// -reference_db does at the image build), and a .tst.json run reads both and
// expects the same row from each. Synthetic data only. Needs the cgo environment
// run_test.go describes.

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/artisoft-io/jetstore/jets/referencedb"
	"github.com/artisoft-io/jetstore/jets/rulestest"
	"github.com/artisoft-io/jetstore/jets/workspace"
	_ "modernc.org/sqlite"
)

const refRules = `# A rules unit test fixture: a lookup on the reference database.
import "data_model/jets_model.jr"

class ref:Line {
  $base_classes = [jets:Entity],
  $data_properties = [
    ref:code1 as text,
    ref:code2 as text,
    ref:indicator as int,
    ref:note as text,
    ref:indicator_ldb as int,
    ref:name as text
  ],
  $as_table = true
};

# Read in place from reference.db.
lookup_table RefPairEdits {
  $csv_file = "lookups/ref/pairs.csv",
  $database = "reference",
  $key = ["CODE1", "CODE2"],
  $columns = ["INDICATOR" as int, "NOTE" as text]
};

# The same file, packaged into lookup.db as every lookup is today.
lookup_table RefPairEditsInLookupDb {
  $csv_file = "lookups/ref/pairs.csv",
  $key = ["CODE1", "CODE2"],
  $columns = ["INDICATOR" as int, "NOTE" as text]
};

# A second reference table, single key.
lookup_table RefNames {
  $csv_file = "lookups/ref/names.csv",
  $database = "reference",
  $key = ["CODE"],
  $columns = ["NAME" as text]
};

volatile_resource refEdit = "refEdit";
volatile_resource refEditLdb = "refEditLdb";
volatile_resource refName = "refName";

[REF01]:
  (?l rdf:type ref:Line).
  (?l ref:code1 ?c1).
  (?l ref:code2 ?c2)
  ->
  (?l refEdit (RefPairEdits lookup (?c1 + ?c2))).
  (?l refEditLdb (RefPairEditsInLookupDb lookup (?c1 + ?c2))).
  (?l refName (RefNames lookup ?c1))
;
[REF02]: (?l refEdit ?r).(?r INDICATOR ?i) -> (?l ref:indicator ?i);
[REF03]: (?l refEdit ?r).(?r NOTE ?n) -> (?l ref:note ?n);
[REF04]: (?l refEditLdb ?r).(?r INDICATOR ?i) -> (?l ref:indicator_ldb ?i);
[REF05]: (?l refName ?r).(?r NAME ?n) -> (?l ref:name ?n);
`

// Synthetic pair edits: a key with two rows, whose first is the one a lookup
// returns; a pair with no row.
const refPairsCsv = "CODE1,CODE2,INDICATOR,NOTE\n" +
	"ZZ001,ZZ002,1,first\n" +
	"ZZ001,ZZ003,0,other\n" +
	"ZZ001,ZZ002,9,second row of the first pair\n"

const refLinesCsv = `jets:key,rdf:type,ref:code1,ref:code2
l1,ref:Line,ZZ001,ZZ002
l2,ref:Line,ZZ001,ZZ003
l3,ref:Line,ZZ009,ZZ002
`

func refTest() string {
	intObj := func(v string) map[string]any { return map[string]any{"value": v, "type": "int"} }
	count0 := func(s, p string) map[string]any {
		return map[string]any{"s": s, "p": p, "count": map[string]any{
			"lhs": map[string]any{"type": "select", "expr": "count"}, "op": "==",
			"rhs": map[string]any{"type": "value", "expr": "0"}}}
	}
	d := map[string]any{
		"test_name": "reference lookup",
		"jetrules_config": map[string]any{
			"process_name": "jet_rules/unit_tests/ref/ref_test.jr", "rule_config": vertexCap(),
		},
		"input_sessions": []any{map[string]any{"name": "three lines", "input": []any{"lines.csv"}}},
		"expected_triples": []any{
			map[string]any{"s": "l1", "p": "ref:indicator", "o": intObj("1")},
			map[string]any{"s": "l1", "p": "ref:note", "o": "first"},
			map[string]any{"s": "l1", "p": "ref:indicator_ldb", "o": intObj("1")},
			map[string]any{"s": "l1", "p": "ref:name", "o": "First code"},
			map[string]any{"s": "l2", "p": "ref:indicator", "o": intObj("0")},
			map[string]any{"s": "l2", "p": "ref:indicator_ldb", "o": intObj("0")},
			count0("l3", "ref:indicator"),
			count0("l3", "ref:indicator_ldb"),
			count0("l3", "ref:name"),
		},
		"excluded_triples": []any{map[string]any{"s": "l1", "p": "ref:indicator", "o": intObj("9")}},
	}
	b, _ := json.MarshalIndent(d, "", "  ")
	return string(b)
}

func TestReferenceTableOnTestWs(t *testing.T) {
	if os.Getenv("RULESTEST_HARNESS_CHILD") == "1" {
		referenceTableChild(t)
		return
	}
	if testing.Short() {
		t.Skip("compiles a workspace")
	}
	u := "jet_rules/unit_tests/ref/"
	files := map[string]string{
		u + "ref_test.jr":        refRules,
		u + "lines.csv":          refLinesCsv,
		u + "ref.tst.json":       refTest(),
		"lookups/ref/pairs.csv": refPairsCsv,
		"lookups/ref/names.csv": "CODE,NAME\nZZ001,First code\nZZ004,Fourth code\n",
	}
	home := stageWorkspace(t, filepath.Join(moduleRoot(t), "jets", "jetrules", "test_ws"), "test_ws",
		[]string{u + "ref_test.jr"}, files)
	// The reference database is a file of the image, outside the workspace.
	t.Setenv(referencedb.EnvVar, filepath.Join(t.TempDir(), "jets_reference", "reference.db"))
	runChild(t, "TestReferenceTableOnTestWs", home, "test_ws")
}

func referenceTableChild(t *testing.T) {
	ws := "test_ws"
	dbPath := referencedb.Path()
	if _, err := workspace.CompileWorkspace(nil, ws, "rulestest",
		workspace.SkipAssetValidation("a scratch workspace compiled for its rules only"),
		workspace.BuildReferenceDb(dbPath)); err != nil {
		t.Fatalf("compiling %s: %v", ws, err)
	}
	root := filepath.Join(os.Getenv("WORKSPACES_HOME"), ws)

	// The reference tables are in reference.db and not in lookup.db.
	inDb := func(path, table string) bool {
		db, err := sql.Open("sqlite", referencedb.URI(path))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return n == 1
	}
	lookupDb := filepath.Join(root, "lookup.db")
	if !inDb(dbPath, "RefPairEdits") || !inDb(dbPath, "RefNames") || inDb(dbPath, "RefPairEditsInLookupDb") {
		t.Errorf("reference.db does not hold the reference tables, and only them")
	}
	if inDb(lookupDb, "RefPairEdits") || inDb(lookupDb, "RefNames") || !inDb(lookupDb, "RefPairEditsInLookupDb") {
		t.Errorf("lookup.db holds a reference table, or not the ordinary one")
	}

	u := "jet_rules/unit_tests/ref/"
	// The rule reads the reference table's first row for the key, as it reads
	// the same file's row from lookup.db.
	r := runTest(root, u+"ref.tst.json")
	wantResult(t, r, rulestest.StatusPass, "")
	if len(r.Checks) != 10 {
		t.Errorf("%d checks, want 10", len(r.Checks))
	}
	// Read in place, read-only: nothing is written beside the file.
	if entries, _ := os.ReadDir(filepath.Dir(dbPath)); len(entries) != 1 {
		t.Errorf("files beside the reference database: %v", entries)
	}
}

// Two rule sets import one reference table's declaration; one reads it, the other
// reads no lookup table. With no reference database at the default path, the
// second runs and the first is an error naming the cause, at the engine's load.
// A test naming its own reference database (reference_db, beside the test) runs
// the first on that file: the rows the compile built, then a copy whose table is
// empty.
const perRuleSetModel = `# A rules unit test fixture: a reference table two rule sets import.
import "data_model/jets_model.jr"

class ref:Line {
  $base_classes = [jets:Entity],
  $data_properties = [ref:code as text, ref:name as text],
  $as_table = true
};

lookup_table ref:CodeNames {
  $csv_file = "lookups/ref/code_names.csv",
  $database = "reference",
  $key = ["CODE"],
  $columns = ["NAME" as text]
};
`

const perRuleSetReader = `# Reads the reference table.
import "jet_rules/unit_tests/ref/ref_model.jr"

volatile_resource refRow = "refRow";

[RR01]: (?l rdf:type ref:Line).(?l ref:code ?c) -> (?l refRow (ref:CodeNames lookup ?c));
[RR02]: (?l refRow ?r).(?r NAME ?n) -> (?l ref:name ?n);
`

const perRuleSetFree = `# Imports the reference table's declaration and reads no lookup table.
import "jet_rules/unit_tests/ref/ref_model.jr"

[RF01]: (?l rdf:type ref:Line).(?l ref:code ?c) -> (?l ref:name ?c);
`

func perRuleSetTest(name, process, referenceDb string, expected []any) string {
	d := map[string]any{
		"test_name":        name,
		"jetrules_config":  map[string]any{"process_name": process, "rule_config": vertexCap()},
		"input_sessions":   []any{map[string]any{"name": "two lines", "input": []any{"lines.csv"}}},
		"expected_triples": expected,
	}
	if referenceDb != "" {
		d["reference_db"] = referenceDb
	}
	b, _ := json.MarshalIndent(d, "", "  ")
	return string(b)
}

func TestReferenceDbPerRuleSetAndPerTest(t *testing.T) {
	if os.Getenv("RULESTEST_HARNESS_CHILD") == "1" {
		referenceDbPerRuleSetChild(t)
		return
	}
	if testing.Short() {
		t.Skip("compiles a workspace")
	}
	u := "jet_rules/unit_tests/ref/"
	count0 := func(s, p string) map[string]any {
		return map[string]any{"s": s, "p": p, "count": map[string]any{
			"lhs": map[string]any{"type": "select", "expr": "count"}, "op": "==",
			"rhs": map[string]any{"type": "value", "expr": "0"}}}
	}
	named := []any{
		map[string]any{"s": "l1", "p": "ref:name", "o": "First code"},
		count0("l2", "ref:name"),
	}
	files := map[string]string{
		u + "ref_model.jr":  perRuleSetModel,
		u + "ref_reader.jr": perRuleSetReader,
		u + "ref_free.jr":   perRuleSetFree,
		u + "lines.csv":     "jets:key,rdf:type,ref:code\nl1,ref:Line,C1\nl2,ref:Line,C9\n",
		u + "free.tst.json": perRuleSetTest("reads no reference table", u+"ref_free.jr", "", []any{
			map[string]any{"s": "l1", "p": "ref:name", "o": "C1"}}),
		u + "reader.tst.json":       perRuleSetTest("the default reference database", u+"ref_reader.jr", "", named),
		u + "reader_own.tst.json":   perRuleSetTest("its own reference database", u+"ref_reader.jr", "own_reference.db", named),
		u + "reader_empty.tst.json": perRuleSetTest("an empty reference table", u+"ref_reader.jr", "empty_reference.db", []any{
			count0("l1", "ref:name"), count0("l2", "ref:name")}),
		"lookups/ref/code_names.csv": "CODE,NAME\nC1,First code\nC2,Second code\n",
	}
	home := stageWorkspace(t, filepath.Join(moduleRoot(t), "jets", "jetrules", "test_ws"), "test_ws",
		[]string{u + "ref_reader.jr", u + "ref_free.jr"}, files)
	// The default reference database does not exist
	t.Setenv(referencedb.EnvVar, filepath.Join(t.TempDir(), "absent", "reference.db"))
	runChild(t, "TestReferenceDbPerRuleSetAndPerTest", home, "test_ws")
}

func referenceDbPerRuleSetChild(t *testing.T) {
	ws := "test_ws"
	root := filepath.Join(os.Getenv("WORKSPACES_HOME"), ws)
	u := "jet_rules/unit_tests/ref/"
	// The compile builds the test's own reference database beside the test, not at
	// the default path, which stays absent
	own := filepath.Join(root, u, "own_reference.db")
	if _, err := workspace.CompileWorkspace(nil, ws, "rulestest",
		workspace.SkipAssetValidation("a scratch workspace compiled for its rules only"),
		workspace.BuildReferenceDb(own)); err != nil {
		t.Fatalf("compiling %s: %v", ws, err)
	}
	if _, err := os.Stat(referencedb.Path()); err == nil {
		t.Fatalf("the default reference database %s exists", referencedb.Path())
	}
	// A copy whose table is empty
	raw, err := os.ReadFile(own)
	if err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(root, u, "empty_reference.db")
	if err := os.WriteFile(empty, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", empty)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM "ref:CodeNames"`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	// A rule set that reads no reference table runs without the file
	wantResult(t, runTest(root, u+"free.tst.json"), rulestest.StatusPass, "")
	// One that reads it is refused at the engine's load, naming the rule set
	wantResult(t, runTest(root, u+"reader.tst.json"), rulestest.StatusError, u+"ref_reader.jr did not load")
	// The test's own file is read in place of the default one
	wantResult(t, runTest(root, u+"reader_own.tst.json"), rulestest.StatusPass, "")
	wantResult(t, runTest(root, u+"reader_empty.tst.json"), rulestest.StatusPass, "")
}
