package jetrules_native_adaptor

// The helpers the native adaptor's tests share: a child process over a compiled copy
// of jets/jetrules/test_ws (runInCompiledTestWs), because package workspace fixes its
// paths at init, and the vertex visit cap a pipeline's rule_config sets
// (withVertexCap).
//
// The tests that use them need libjets.so: set CGO_CFLAGS, CGO_LDFLAGS and
// LD_LIBRARY_PATH to a build of this commit, and run them with -count=1.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/artisoft-io/jetstore/jets/compute_pipes"
)

const engineModeChildEnv = "JETS_NATIVE_ENGINE_MODE_TEST_HOME"

// testVertexCap is the vertex visit cap withVertexCap sets: 10,000 visits, the Go
// engine's default, which the tests moved here from the Go adaptor ran under, and
// now C++'s own default as well.
const testVertexCap = 10000

// withVertexCap asserts (jets:iState jets:max_vertex_visits testVertexCap) into the
// engine's meta graph, before its first rdf session, as a pipeline's rule_config
// is. C++ once had no cap without it, and a rule that stopped terminating
// hung the test to its timeout; the cap is kept explicit, so the tests do not
// depend on the default.
func withVertexCap(t *testing.T, engine compute_pipes.JetRuleEngine) {
	t.Helper()
	jr := engine.JetResources()
	if err := engine.Insert(jr.Jets__istate, jr.Jets__max_vertex_visits,
		engine.GetMetaResourceManager().NewIntLiteral(testVertexCap)); err != nil {
		t.Fatalf("asserting the vertex visit cap: %v", err)
	}
}

// runInCompiledTestWs copies test_ws to a scratch WORKSPACES_HOME and re-runs the
// test in a child process pointed at it.
func runInCompiledTestWs(t *testing.T) {
	t.Helper()
	wd, err := os.Getwd() // jets/compute_pipes/jetrules_native_adaptor
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	home := t.TempDir()
	wsDir := filepath.Join(home, "test_ws")
	if out, err := exec.Command("cp", "-r", filepath.Join(root, "jets", "jetrules", "test_ws"), wsDir).CombinedOutput(); err != nil {
		t.Fatalf("copying test_ws: %v\n%s", err, out)
	}
	ctlPath := filepath.Join(wsDir, "workspace_control.json")
	raw, err := os.ReadFile(ctlPath)
	if err != nil {
		t.Fatal(err)
	}
	var ctl map[string]any
	if err := json.Unmarshal(raw, &ctl); err != nil {
		t.Fatal(err)
	}
	ctl["workspace_name"] = "test_ws" // the compiler builds its paths from it
	if raw, err = json.MarshalIndent(ctl, "", "  "); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ctlPath, raw, 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(),
		"WORKSPACES_HOME="+home,
		"WORKSPACE=test_ws",
		"JETS_WORKSPACE_DB_SCHEMA_SCRIPT="+filepath.Join(root, "jets", "workspace_schema.sql"),
		engineModeChildEnv+"=1",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s failed in the child process: %v\n%s", t.Name(), err, out)
	}
	if testing.Verbose() {
		t.Logf("child process:\n%s", out)
	}
}
