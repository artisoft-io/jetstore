package jetrules_native_adaptor

// DEFECTS READ FROM THE CODE, PINNED ON THE C++ ENGINE.
//
// A benchmark review read these engine
// differences from the code and registered them without running
// them. Each test ran the C++ engine and the Go engine through the adaptor interface
// (compute_pipes.JetRulesFactory) and asserted their behaviour; both were resolved
// to C++'s meaning. The Go engine was retired on 2026-10-22, so
// the tests now run the C++ engine alone and pin what it does.
//
// Needs the cgo environment, as compiled_test_ws_test.go does: CGO_CFLAGS, CGO_LDFLAGS and
// LD_LIBRARY_PATH set to a libjets.so built from this commit. Each test runs in a
// child process over a compiled copy of jets/jetrules/test_ws (runInCompiledTestWs),
// and a C++ engine that does not build fails it. Run with -count=1.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/artisoft-io/jetstore/jets/compute_pipes"
	"github.com/artisoft-io/jetstore/jets/workspace"
)

// defectsMainRuleFile is the rule file the tests add to their scratch copy of test_ws.
const defectsMainRuleFile = "jet_rules/engine_defects_main.jr"

const defectsModel = `# Data model for the rule engine defect tests (rule_defects_test.go).
class ex:Item {
  $base_classes = [jets:Entity],
  $data_properties = [
    ex:zip                    as text,
    ex:zip3                   as text,
    ex:fullName               as text,
    ex:firstName              as text,
    ex:lastName               as text,
    ex:retractFlag            as text,
    ex:retractOut             as int
  ],
  $as_table = true
};
`

// The patterns are the five production rules' that use literal_regex: one client
// workspace's zip-code prefix rule, used in three of its processes, and another's
// two name splitters.
const defectsRules = `# Main rule file for the rule engine defect tests (rule_defects_test.go).
import "data_model/jets_model.jr"
import "data_model/engine_defects_model.jr"

[EX_Zip3]:
  (?x rdf:type ex:Item).(?x ex:zip ?z)
  ->
  (?x ex:zip3 (?z literal_regex "^(\d\d\d)"))
;

[EX_Retract]:
  (?x ex:retractFlag "on")
  ->
  (?x ex:retractOut 1)
;

[EX_FirstName]:
  (?x rdf:type ex:Item).(?x ex:fullName ?n)
  ->
  (?x ex:firstName (?n literal_regex ",\s+(\w+)")).
  (?x ex:lastName (?n literal_regex "(.*?),"))
;
`

// defectsScratchWorkspace adds the defect tests' rule file to the scratch test_ws of
// the child process and compiles it.
func defectsScratchWorkspace(t *testing.T) {
	t.Helper()
	wsDir := filepath.Join(os.Getenv("WORKSPACES_HOME"), "test_ws")
	write := func(rel, content string) {
		if err := os.WriteFile(filepath.Join(wsDir, rel), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("data_model/engine_defects_model.jr", defectsModel)
	write(defectsMainRuleFile, defectsRules)
	ctlPath := filepath.Join(wsDir, "workspace_control.json")
	raw, err := os.ReadFile(ctlPath)
	if err != nil {
		t.Fatal(err)
	}
	var ctl map[string]any
	if err := json.Unmarshal(raw, &ctl); err != nil {
		t.Fatal(err)
	}
	ruleSets, _ := ctl["rule_sets"].([]any)
	if !slices.Contains(ruleSets, any(defectsMainRuleFile)) {
		ctl["rule_sets"] = append(ruleSets, defectsMainRuleFile)
	}
	if raw, err = json.MarshalIndent(ctl, "", "  "); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ctlPath, raw, 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := workspace.CompileWorkspace(nil, "test_ws", "test",
		workspace.SkipAssetValidation("rule engine defect tests: test_ws has no user flows")); err != nil {
		t.Fatalf("compiling the scratch test_ws: %v\n%s", err, out)
	}
}

// defectsEngine builds the C++ engine on defectsMainRuleFile, with the vertex visit cap.
func defectsEngine(t *testing.T) compute_pipes.JetRuleEngine {
	t.Helper()
	native, err := NewJetRulesFactory().NewJetRuleEngine(nil, defectsMainRuleFile, false)
	if err != nil {
		t.Fatalf("building the C++ engine: %v", err)
	}
	t.Cleanup(func() { native.Release() })
	withVertexCap(t, native)
	return native
}

// TestRegression_RetractDeletes was TestDefect_NativeRetractErases, which
// reproduced a defect: the adaptors' Retract disagreed. The native
// adaptor's erased every support of the triple without telling the rete; the
// Go adaptor's called the session's inferred-only retraction, so it never removed a
// triple asserted through the adaptor.
//
// Decided: the engines retract an inferred triple themselves,
// through the session's inferred-only retraction; the adaptor's Retract is
// for an asserted fact and means delete. Both adaptors then erased (the Go one
// through its session's Erase; JetRdfSessionNative.Retract through the bridge's
// erase, which now tells the rete), and the rete withdraws what
// depended on the fact at the next ExecuteRules.
//
// The rule [EX_Retract] (?x ex:retractFlag "on") -> (?x ex:retractOut 1): assert the flag
// twice, run the rules, Retract the flag once, run them again. The flag is gone at
// once, whatever the count, and its consequent after the second run (both engines
// agreed from then until the Go engine's retirement).
//
// Reachability: nothing outside tests calls the adaptor's Retract (searched
// 2026-10-20 across jets/ and the four workspaces).
func TestRegression_RetractDeletes(t *testing.T) {
	if os.Getenv(engineModeChildEnv) == "" {
		runInCompiledTestWs(t)
		return
	}
	defectsScratchWorkspace(t)
	type outcome struct {
		inferred, retracted, flagAfterRetract, inferredAfterRun bool
	}
	engine := defectsEngine(t)
	const name = "native"
	{
		ses, err := engine.NewRdfSession()
		if err != nil {
			t.Fatalf("%s: NewRdfSession: %v", name, err)
		}
		rm := ses.GetResourceManager()
		s, flag, on := rm.NewResource("retract_s"), rm.NewResource("ex:retractFlag"), rm.NewTextLiteral("on")
		out, one := rm.NewResource("ex:retractOut"), rm.NewIntLiteral(1)
		for i := 0; i < 2; i++ { // asserted twice
			if err := ses.Insert(s, flag, on); err != nil {
				t.Fatalf("%s: Insert: %v", name, err)
			}
		}
		rete, err := ses.NewReteSession(defectsMainRuleFile)
		if err != nil {
			t.Fatalf("%s: NewReteSession: %v", name, err)
		}
		if err := rete.ExecuteRules(); err != nil {
			t.Fatalf("%s: ExecuteRules: %v", name, err)
		}
		var oc outcome
		oc.inferred = ses.Contains(s, out, one)
		if oc.retracted, err = ses.Retract(s, flag, on); err != nil {
			t.Fatalf("%s: Retract: %v", name, err)
		}
		oc.flagAfterRetract = ses.Contains(s, flag, on)
		if err := rete.ExecuteRules(); err != nil {
			t.Fatalf("%s: ExecuteRules after Retract: %v", name, err)
		}
		oc.inferredAfterRun = ses.Contains(s, out, one)
		rete.Release()
		ses.Release()
		want := outcome{inferred: true, retracted: true, flagAfterRetract: false, inferredAfterRun: false}
		if oc != want {
			t.Errorf("%+v, want %+v (Retract deletes the asserted fact, and the rete withdraws its consequent)", oc, want)
		}
	}
}

// describe renders an adaptor node for comparison: <absent>, <null>, or its text.
func describe(n compute_pipes.RdfNode) string {
	switch {
	case n == nil || n.IsNil():
		return "<absent>"
	case n.Type() == "null":
		return "<null>"
	default:
		return fmt.Sprintf("%v", n.Value())
	}
}

// TestDefect_LiteralRegexEngines holds a defect fixed
// through a compiled rule: literal_regex returns capture group 1, or null on no
// match, C++'s meaning (RegexVisitor, jets/rete/expr_op_strings.h). Until
// the fix the Go engine, since retired, returned the whole match, or an empty
// string on no match.
//
// Inputs: the zip-code rule's "^(\d\d\d)" on "12345" and "N/A", and the name splitters' ",\s+(\w+)"
// and "(.*?)," on "DOE, JOHN".
func TestDefect_LiteralRegexEngines(t *testing.T) {
	if os.Getenv(engineModeChildEnv) == "" {
		runInCompiledTestWs(t)
		return
	}
	defectsScratchWorkspace(t)
	type probe struct{ subject, inProp, in, outProp string }
	probes := []probe{
		{"zip_digits", "ex:zip", "12345", "ex:zip3"},
		{"zip_na", "ex:zip", "N/A", "ex:zip3"},
		{"name", "ex:fullName", "DOE, JOHN", "ex:firstName"},
		{"name", "ex:fullName", "DOE, JOHN", "ex:lastName"},
	}
	engine := defectsEngine(t)
	const name = "native"
	var got []string
	{
		ses, err := engine.NewRdfSession()
		if err != nil {
			t.Fatalf("%s: NewRdfSession: %v", name, err)
		}
		rm := ses.GetResourceManager()
		rdfType, item := rm.NewResource("rdf:type"), rm.NewResource("ex:Item")
		for _, p := range probes {
			s := rm.NewResource(p.subject)
			if err := ses.Insert(s, rdfType, item); err != nil {
				t.Fatal(err)
			}
			if err := ses.Insert(s, rm.NewResource(p.inProp), rm.NewTextLiteral(p.in)); err != nil {
				t.Fatal(err)
			}
		}
		rete, err := ses.NewReteSession(defectsMainRuleFile)
		if err != nil {
			t.Fatalf("%s: NewReteSession: %v", name, err)
		}
		if err := rete.ExecuteRules(); err != nil {
			t.Fatalf("%s: ExecuteRules: %v", name, err)
		}
		for _, p := range probes {
			got = append(got, describe(ses.GetObject(rm.NewResource(p.subject), rm.NewResource(p.outProp))))
		}
		rete.Release()
		ses.Release()
	}
	want := []string{"123", "<absent>", "JOHN", "DOE"}
	if !slices.Equal(got, want) {
		t.Errorf("%q, want %q, C++'s meaning", got, want)
	}
}
