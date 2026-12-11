package workspace

// A workspace compile through the rule compiler: a main rule file declares two
// reference tables and an ordinary lookup. Every compile records the reference
// tables in workspace.db and keeps them out of lookup.db; only the compile given
// BuildReferenceDb builds the reference database, and it refuses naming every
// absent file.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
)

const referenceRules = `# A rule file declaring reference tables.
import "data_model/jets_model.jr"

lookup_table example:PairEditLookup {
  $csv_file = "lookups/pair_edits/pairs.csv",
  $client_supplied = "pair_edits",
  # Its rows are in the reference database, built at the image build
  $database = "reference",
  $key = ["CODE1", "CODE2"],
  $columns = ["INDICATOR" as int, "RATE" as double, "ACTIVE" as bool, "NOTE" as text, "EFFECTIVE_DATE" as date]
};

lookup_table example:ProviderLookup {
  $csv_file = "lookups/providers/providers.csv",
  $database = "reference",
  $key = ["ID"],
  $columns = ["NAME" as text]
};

lookup_table example:ShippedLookup {
  $csv_file = "lookups/providers/providers.csv",
  $key = ["ID"],
  $columns = ["NAME" as text]
};

[UT_RDB_10]:
  (?s rdf:type jets:Entity).
  (?s jets:key ?k)
  ->
  (?s rdfs:label (example:PairEditLookup lookup ?k))
;
`

func TestCompileWithReferenceTables(t *testing.T) {
	if scenario := os.Getenv("REFERENCE_DB_CHILD"); scenario != "" {
		referenceCompileChild(t, scenario)
		return
	}
	for _, scenario := range []string{"built", "recorded", "absent"} {
		t.Run(scenario, func(t *testing.T) {
			home := t.TempDir()
			ws := filepath.Join(home, "test_ws")
			if out, err := exec.Command("cp", "-r", "../jetrules/test_ws", ws).CombinedOutput(); err != nil {
				t.Fatalf("copying test_ws: %v\n%s", err, out)
			}
			_ = os.Remove(filepath.Join(ws, "workspace.db"))
			_ = os.Remove(filepath.Join(ws, "lookup.db"))
			writeFile(t, ws, "jet_rules/reference_main.jr", referenceRules)
			// The ordinary lookup reads the providers' file, which every compile
			// needs; the pair edits are supplied only when the build is to pass.
			writeFile(t, ws, "lookups/providers/providers.csv", providersCsv)
			if scenario != "absent" {
				writeFile(t, ws, "lookups/pair_edits/pairs.csv", pairsCsv)
				writeManifest(t, ws, pairsEntry())
			}
			ctlPath := filepath.Join(ws, "workspace_control.json")
			var ctl map[string]any
			if err := json.Unmarshal(readBytes(t, ctlPath), &ctl); err != nil {
				t.Fatal(err)
			}
			ctl["rule_sets"] = append(ctl["rule_sets"].([]any), "jet_rules/reference_main.jr")
			raw, err := json.Marshal(ctl)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(ctlPath, raw, 0644); err != nil {
				t.Fatal(err)
			}
			schema, err := filepath.Abs("../workspace_schema.sql")
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestCompileWithReferenceTables$", "-test.count=1", "-test.v")
			cmd.Env = append(os.Environ(), "REFERENCE_DB_CHILD="+scenario, "WORKSPACES_HOME="+home, "WORKSPACE=test_ws",
				"JETS_WORKSPACE_DB_SCHEMA_SCRIPT="+schema, "REFERENCE_DB_PATH="+filepath.Join(home, "jets_reference", "reference.db"),
				"REFERENCE_SOURCES_PATH="+filepath.Join(home, "jets_build", "reference_sources.txt"))
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "--- PASS: TestCompileWithReferenceTables") {
				t.Fatalf("child compile: %v\n%s", err, out)
			}
		})
	}
}

func referenceCompileChild(t *testing.T, scenario string) {
	wsDir := filepath.Join(workspaceHome, "test_ws")
	ctl, err := rete.LoadWorkspaceControl(filepath.Join(wsDir, "workspace_control.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctl.WorkspaceName = "test_ws"
	dbPath := os.Getenv("REFERENCE_DB_PATH")
	sourcesPath := os.Getenv("REFERENCE_SOURCES_PATH")
	opts := []CompileOption{WriteReferenceSources(sourcesPath)}
	if scenario != "recorded" {
		opts = append(opts, BuildReferenceDb(dbPath))
	}
	out, err := compileWorkspaceV2(nil, ctl, "reference_db", opts...)
	// The list of the files only the reference database reads: the pair edits'
	// file when it is built, and not the providers' file, which lookup.db reads
	// too; empty when no reference database is built; none when the build is
	// refused.
	sources, serr := os.ReadFile(sourcesPath)
	switch scenario {
	case "built":
		if serr != nil || string(sources) != "lookups/pair_edits/pairs.csv\n" {
			t.Errorf("reference sources %q, %v", sources, serr)
		}
	case "recorded":
		if serr != nil || len(sources) != 0 {
			t.Errorf("reference sources of a compile that built no reference database: %q, %v", sources, serr)
		}
	case "absent":
		if !errors.Is(serr, os.ErrNotExist) {
			t.Errorf("a refused build wrote its reference sources: %q, %v", sources, serr)
		}
	}
	switch scenario {
	case "absent":
		var rerr *ReferenceDbError
		if !errors.As(err, &rerr) {
			t.Fatalf("the compile must refuse the reference database: %v\n%s", err, out)
		}
		assertContains(t, err.Error(), "lookup example:PairEditLookup", "lookups/pair_edits/pairs.csv", "- id: pair_edits")
		if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a refused build left %s: %v", dbPath, err)
		}
		return
	case "recorded":
		if err != nil {
			t.Fatalf("the compile must succeed: %v\n%s", err, out)
		}
		assertContains(t, out, "2 reference table(s) recorded in workspace.db, not packaged into lookup.db")
		if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a compile without -reference_db wrote %s: %v", dbPath, err)
		}
	case "built":
		if err != nil {
			t.Fatalf("the compile must succeed: %v\n%s", err, out)
		}
		assertContains(t, out, "Reference database built at "+dbPath, "2 table(s), 6 row(s)")
		rdb := openRO(t, dbPath)
		var n int
		if err := rdb.QueryRow(`SELECT count(*) FROM "example:PairEditLookup" WHERE "jets:key" = 'ZZ001ZZ002'`).Scan(&n); err != nil || n != 2 {
			t.Errorf("pair rows: %d, %v", n, err)
		}
	}
	// Whether built or not: workspace.db names the database of each lookup, and
	// lookup.db holds the ordinary one only.
	wdb, err := sql.Open("sqlite", "file:"+filepath.Join(wsDir, "workspace.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer wdb.Close()
	got := map[string]string{}
	rows, err := wdb.Query(`SELECT name, COALESCE(db_name, '(lookup.db)') FROM lookup_tables WHERE name LIKE 'example:%'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name, db string
		if err := rows.Scan(&name, &db); err != nil {
			t.Fatal(err)
		}
		got[name] = db
	}
	rows.Close()
	want := map[string]string{"example:PairEditLookup": "reference", "example:ProviderLookup": "reference",
		"example:ShippedLookup": "(lookup.db)"}
	if len(got) != len(want) {
		t.Errorf("workspace.db lookup_tables: %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("workspace.db lookup_tables %s db_name %q, want %q", k, got[k], v)
		}
	}
	var cols int
	if err := wdb.QueryRow(`SELECT count(*) FROM lookup_columns c JOIN lookup_tables t ON t.key = c.lookup_table_key
	  WHERE t.name = 'example:PairEditLookup'`).Scan(&cols); err != nil || cols != 5 {
		t.Errorf("reference table columns in workspace.db: %d, %v", cols, err)
	}
	ldb := openRO(t, filepath.Join(wsDir, "lookup.db"))
	var names []string
	lrows, err := ldb.Query(`SELECT name FROM sqlite_schema WHERE type = 'table' AND name LIKE 'example:%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	for lrows.Next() {
		var name string
		lrows.Scan(&name)
		names = append(names, name)
	}
	lrows.Close()
	if strings.Join(names, ",") != "example:ShippedLookup" {
		t.Errorf("lookup.db example tables: %v", names)
	}
}
