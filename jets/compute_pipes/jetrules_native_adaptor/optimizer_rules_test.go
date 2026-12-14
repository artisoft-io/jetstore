package jetrules_native_adaptor

// THE RULE OPTIMIZER COMPUTES WHAT THE AUTHORED ORDER COMPUTES.
//
// The compiler reorders a rule's antecedents unless the rule sets o=false
// (OptimizeJetruleNode, jets/compilerv2/compiler/jet_rule_listener_optimization.go).
// Each rule below has a twin with o=false and its own output property, and both run on
// one graph: whatever the optimizer does to the order, the two must infer the same.
// jets/compilerv2/compiler/jet_rule_listener_optimization_pinned_test.go pins the order
// itself; this pins what the C++ engine computes from it.
//
// Needs the cgo environment, as compiled_test_ws_test.go does, and runs in a child process
// over a compiled copy of jets/jetrules/test_ws (runInCompiledTestWs). Run with -count=1.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/artisoft-io/jetstore/jets/compute_pipes"
	"github.com/artisoft-io/jetstore/jets/workspace"
)

const optMainRuleFile = "jet_rules/optimizer_test_main.jr"

const optModel = `# Data model for the rule optimizer test (optimizer_rules_test.go).
class ex:OptItem {
  $base_classes = [jets:Entity],
  $data_properties = [
    ex:amount                 as int,
    ex:limit                  as int,
    ex:openOn                 as int,
    ex:openOff                as int,
    ex:open2On                as int,
    ex:open2Off               as int,
    ex:planOn                 as resource,
    ex:planOff                as resource,
    ex:overOn                 as int,
    ex:overOff                as int
  ],
  $as_table = true
};
`

// Each pair: the rule as the optimizer orders it, and its twin as authored. OPT_NEG has a
// negated term after an rdf:type term; OPT_NEG_AMOUNT's negated term scores above the
// term binding ?c (rdf:type's bonus), and OPT_NEG_PLAN's above the terms binding ?p;
// OPT_FLT's filter reads two variables bound by
// different terms.
const optRules = `# Main rule file for the rule optimizer test (optimizer_rules_test.go).
import "data_model/jets_model.jr"
import "data_model/optimizer_test_model.jr"

resource ex:Closed = "ex:Closed";
resource ex:Inactive = "ex:Inactive";
resource ex:member = "ex:member";
resource ex:plan = "ex:plan";
resource ex:status = "ex:status";

[OPT_NEG]:
  (?c rdf:type ex:OptItem).(?c ex:amount ?v).not(?c rdf:type ex:Closed)
  ->
  (?c ex:openOn ?v)
;
[OPT_NEG_AUTHORED, o=false]:
  (?c rdf:type ex:OptItem).(?c ex:amount ?v).not(?c rdf:type ex:Closed)
  ->
  (?c ex:openOff ?v)
;

[OPT_NEG_AMOUNT]:
  (?c ex:amount ?v).not(?c rdf:type ex:Closed)
  ->
  (?c ex:open2On ?v)
;
[OPT_NEG_AMOUNT_AUTHORED, o=false]:
  (?c ex:amount ?v).not(?c rdf:type ex:Closed)
  ->
  (?c ex:open2Off ?v)
;

[OPT_NEG_PLAN]:
  (?c ex:member ?m).(?m ex:plan ?p).not(?p ex:status ex:Inactive)
  ->
  (?c ex:planOn ?p)
;
[OPT_NEG_PLAN_AUTHORED, o=false]:
  (?c ex:member ?m).(?m ex:plan ?p).not(?p ex:status ex:Inactive)
  ->
  (?c ex:planOff ?p)
;

[OPT_FLT]:
  (?c ex:amount ?v).(?c ex:limit ?l).[?v > ?l].(?c rdf:type ex:OptItem)
  ->
  (?c ex:overOn ?v)
;
[OPT_FLT_AUTHORED, o=false]:
  (?c ex:amount ?v).(?c ex:limit ?l).[?v > ?l].(?c rdf:type ex:OptItem)
  ->
  (?c ex:overOff ?v)
;
`

func TestOptimizerComputesWhatTheAuthoredOrderComputes(t *testing.T) {
	if os.Getenv(engineModeChildEnv) == "" {
		runInCompiledTestWs(t)
		return
	}
	wsDir := filepath.Join(os.Getenv("WORKSPACES_HOME"), "test_ws")
	write := func(rel, content string) {
		if err := os.WriteFile(filepath.Join(wsDir, rel), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("data_model/optimizer_test_model.jr", optModel)
	write(optMainRuleFile, optRules)
	ctlPath := filepath.Join(wsDir, "workspace_control.json")
	raw, err := os.ReadFile(ctlPath)
	if err != nil {
		t.Fatal(err)
	}
	var ctl map[string]any
	if err := json.Unmarshal(raw, &ctl); err != nil {
		t.Fatal(err)
	}
	ctl["rule_sets"] = append(ctl["rule_sets"].([]any), optMainRuleFile)
	if raw, err = json.MarshalIndent(ctl, "", "  "); err != nil {
		t.Fatal(err)
	}
	write("workspace_control.json", string(raw))
	if out, err := workspace.CompileWorkspace(nil, "test_ws", "test-opt",
		workspace.SkipAssetValidation("rule optimizer test: test_ws has no user flows")); err != nil {
		t.Fatalf("compiling the scratch test_ws: %v\n%s", err, out)
	}
	engine, err := NewJetRulesFactory().NewJetRuleEngine(nil, optMainRuleFile, false)
	if err != nil {
		t.Fatalf("building the C++ engine: %v", err)
	}
	defer engine.Release()
	withVertexCap(t, engine)

	ses, err := engine.NewRdfSession()
	if err != nil {
		t.Fatalf("NewRdfSession: %v", err)
	}
	defer ses.Release()
	rm := ses.GetResourceManager()
	r := rm.NewResource
	insert := func(s, p string, o compute_pipes.RdfNode) {
		t.Helper()
		if err := ses.Insert(r(s), r(p), o); err != nil {
			t.Fatalf("Insert(%s %s %v): %v", s, p, o, err)
		}
	}
	// c1 is open, c2 is closed: OPT_NEG infers c1's amount and not c2's
	insert("c1", "rdf:type", r("ex:OptItem"))
	insert("c1", "ex:amount", rm.NewIntLiteral(10))
	insert("c2", "rdf:type", r("ex:OptItem"))
	insert("c2", "ex:amount", rm.NewIntLiteral(20))
	insert("c2", "rdf:type", r("ex:Closed"))
	// c1's member's plan p1 is active, c3's member's plan p2 is inactive
	insert("c1", "ex:member", r("m1"))
	insert("m1", "ex:plan", r("p1"))
	insert("c3", "ex:member", r("m3"))
	insert("m3", "ex:plan", r("p2"))
	insert("p2", "ex:status", r("ex:Inactive"))
	// c4 is over its limit, c5 is not
	for _, c := range []struct {
		s             string
		amount, limit int
	}{{"c4", 50, 40}, {"c5", 30, 40}} {
		insert(c.s, "rdf:type", r("ex:OptItem"))
		insert(c.s, "ex:amount", rm.NewIntLiteral(c.amount))
		insert(c.s, "ex:limit", rm.NewIntLiteral(c.limit))
	}

	rete, err := ses.NewReteSession(optMainRuleFile)
	if err != nil {
		t.Fatalf("NewReteSession: %v", err)
	}
	defer rete.Release()
	if err := rete.ExecuteRules(); err != nil {
		t.Fatalf("ExecuteRules: %v", err)
	}

	// GetObject of a pair with no object gives a node whose IsNil dereferences nil, so
	// ContainsSP answers first
	object := func(s, p string) string {
		if !ses.ContainsSP(r(s), r(p)) {
			return "<absent>"
		}
		return describe(ses.GetObject(r(s), r(p)))
	}
	for _, pair := range []struct{ on, off string }{
		{"ex:openOn", "ex:openOff"}, {"ex:open2On", "ex:open2Off"}, {"ex:planOn", "ex:planOff"},
		{"ex:overOn", "ex:overOff"},
	} {
		for _, s := range []string{"c1", "c2", "c3", "c4", "c5"} {
			if on, off := object(s, pair.on), object(s, pair.off); on != off {
				t.Errorf("(%s %s ?o) is %s with the optimizer, (%s %s ?o) %s as authored", s, pair.on, on, s, pair.off, off)
			}
		}
	}
	// and the authored rules computed what they should, so the comparison is not of two
	// empty sets
	for _, want := range []struct{ s, p, o string }{
		{"c1", "ex:openOff", "10"}, {"c4", "ex:openOff", "50"}, {"c4", "ex:overOff", "50"},
		{"c1", "ex:open2Off", "10"}, {"c5", "ex:open2Off", "30"}, {"c1", "ex:planOff", "p1"},
	} {
		if got := object(want.s, want.p); got != want.o {
			t.Errorf("(%s %s ?o) is %s, want %s", want.s, want.p, got, want.o)
		}
	}
	for _, none := range []struct{ s, p string }{
		{"c2", "ex:openOff"}, {"c2", "ex:open2Off"}, {"c3", "ex:planOff"}, {"c5", "ex:overOff"},
	} {
		if got := object(none.s, none.p); got != "<absent>" {
			t.Errorf("(%s %s ?o) is %s, want none", none.s, none.p, got)
		}
	}
}
