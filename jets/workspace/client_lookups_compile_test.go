package workspace

// A workspace compile through the rule compiler: a main rule file declares
// two client-supplied lookups with $client_supplied, and the compile builds
// when the client's workspace supplies and pins them, and refuses naming both
// when it does not.

import (
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
)

const clientLookupRules = `# A rule file declaring lookups the client's workspace supplies.
import "data_model/jets_model.jr"

lookup_table example:CodeLookup {
  $csv_file = "lookups/example_codes/codes.csv",
  # The client's workspace supplies this file, pinned in lookups/manifest.yaml
  $client_supplied = "example_codes",
  $key = ["CODE"],
  $columns = ["DESCRIPTION" as text]
};

lookup_table example:RateLookup {
  $csv_file = "lookups/example_rates/rates.csv",
  $client_supplied = "example_rates",
  $key = ["CODE"],
  $columns = ["RATE" as double]
};

[UT_CL_10]:
  (?s rdf:type jets:Entity).
  (?s jets:key ?k)
  ->
  (?s rdfs:label (example:CodeLookup lookup ?k))
;
`

func TestCompileWithClientSuppliedLookups(t *testing.T) {
	if scenario := os.Getenv("CLIENT_LOOKUPS_CHILD"); scenario != "" {
		ctl, err := rete.LoadWorkspaceControl(filepath.Join(workspaceHome, "test_ws", "workspace_control.json"))
		if err != nil {
			t.Fatal(err)
		}
		ctl.WorkspaceName = "test_ws"
		out, err := compileWorkspaceV2(nil, ctl, "client_lookups")
		switch scenario {
		case "supplied":
			if err != nil {
				t.Fatalf("the compile must succeed: %v\n%s", err, out)
			}
			assertContains(t, out, "2 client-supplied lookup(s) checked against lookups/manifest.yaml, 1 of them stand-ins")
			db, err := sql.Open("sqlite", "file:"+filepath.Join(workspaceHome, "test_ws", "lookup.db")+"?mode=ro")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var version string
			var standin int
			err = db.QueryRow(`SELECT version, standin FROM "__jets_client_lookups__" WHERE lookup_name = 'example:CodeLookup'`).Scan(&version, &standin)
			if err != nil || version != "synthetic-1" || standin != 1 {
				t.Errorf("recorded entry: version %q standin %d err %v", version, standin, err)
			}
			var n int
			if err := db.QueryRow(`SELECT count(*) FROM "example:RateLookup"`).Scan(&n); err != nil || n != 2 {
				t.Errorf("example:RateLookup rows: %d, %v", n, err)
			}
		case "absent":
			if err == nil {
				t.Fatalf("the compile must refuse:\n%s", out)
			}
			t.Logf("refusal:\n%v", err)
			assertContains(t, err.Error(), "lookup example:CodeLookup", "lookup example:RateLookup",
				"lookups/example_codes/codes.csv", "lookups/example_rates/rates.csv", "- id: example_codes", "- id: example_rates")
		}
		return
	}
	for _, scenario := range []string{"supplied", "absent"} {
		t.Run(scenario, func(t *testing.T) {
			home := t.TempDir()
			ws := filepath.Join(home, "test_ws")
			if out, err := exec.Command("cp", "-r", "../jetrules/test_ws", ws).CombinedOutput(); err != nil {
				t.Fatalf("copying test_ws: %v\n%s", err, out)
			}
			_ = os.Remove(filepath.Join(ws, "workspace.db"))
			_ = os.Remove(filepath.Join(ws, "lookup.db"))
			writeFile(t, ws, "jet_rules/client_lookups_main.jr", clientLookupRules)
			if scenario == "supplied" {
				writeFile(t, ws, "lookups/example_codes/codes.csv", codesCsv)
				writeFile(t, ws, "lookups/example_rates/rates.csv", ratesCsv)
				writeManifest(t, ws, codesEntry(), ratesEntry())
			}
			ctlPath := filepath.Join(ws, "workspace_control.json")
			var ctl map[string]any
			if err := json.Unmarshal(readBytes(t, ctlPath), &ctl); err != nil {
				t.Fatal(err)
			}
			ctl["rule_sets"] = append(ctl["rule_sets"].([]any), "jet_rules/client_lookups_main.jr")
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
			cmd := exec.Command(os.Args[0], "-test.run=^TestCompileWithClientSuppliedLookups$", "-test.count=1", "-test.v")
			cmd.Env = append(os.Environ(), "CLIENT_LOOKUPS_CHILD="+scenario, "WORKSPACES_HOME="+home, "WORKSPACE=test_ws",
				"JETS_WORKSPACE_DB_SCHEMA_SCRIPT="+schema)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("child compile: %v\n%s", err, out)
			}
			if scenario == "absent" && !strings.Contains(string(out), "client-supplied lookups refused") {
				t.Errorf("the child did not report the refusal:\n%s", out)
			}
		})
	}
}
