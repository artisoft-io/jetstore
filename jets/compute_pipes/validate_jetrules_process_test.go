package compute_pipes

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
)

// A jetrules step whose process_name names no rule sequence and no rule set of
// the workspace is refused when the pipeline starts, naming the process, the
// step and the value. Before, the start accepted it and every node of the step
// failed with "no rulesets found".

func rulesPipe(processName string) []PipeSpec {
	return []PipeSpec{{
		Type:         "fan_out",
		InputChannel: InputChannelConfig{Name: "input_row"},
		Apply: []TransformationSpec{{
			Type:           "jetrules",
			JetrulesConfig: &JetrulesSpec{ProcessName: processName},
		}},
	}}
}

func testWorkspaceControl() *rete.WorkspaceControl {
	return rete.NewWorkspaceControl(
		[]string{"jet_rules/a_main.jr", "jet_rules/b_main.jr"},
		[]rete.RuleSequence{*rete.NewRuleSequence("A_SEQ", []string{"jet_rules/a_main.jr", "jet_rules/b_main.jr"})})
}

func TestValidateJetrulesProcessNames(t *testing.T) {
	wc := testWorkspaceControl()
	loads := 0
	load := func() (*rete.WorkspaceControl, error) { loads++; return wc, nil }
	env := map[string]any{"${RULES}": "A_SEQ", "${NO_SUCH}": "NO_SUCH_SEQ"}
	mapStep := ConditionalPipeSpec{StepName: "map", PipesConfig: []PipeSpec{{Type: "fan_out",
		InputChannel: InputChannelConfig{Name: "input_row"},
		Apply:        []TransformationSpec{{Type: "map_record"}}}}}
	override := func(then TransformationSpec) *ComputePipesConfig {
		return &ComputePipesConfig{ConditionalPipesConfig: []ConditionalPipeSpec{{StepName: "later",
			PipesConfig: []PipeSpec{{Type: "fan_out", InputChannel: InputChannelConfig{Name: "input_row"},
				Apply: []TransformationSpec{{Type: "map_record", ConditionalConfig: []*ConditionalTransformationSpec{{
					When: ExpressionNode{Type: "value", Expr: "1"}, Then: then}}}}}}}}}
	}
	cases := []struct {
		name    string
		doc     *ComputePipesConfig
		refused []string // what the refusal names, or nil for accepted
	}{
		{"a rule sequence", &ComputePipesConfig{PipesConfig: rulesPipe("A_SEQ")}, nil},
		{"a rule set", &ComputePipesConfig{PipesConfig: rulesPipe("jet_rules/b_main.jr")}, nil},
		{"a variable naming a rule sequence", &ComputePipesConfig{PipesConfig: rulesPipe("${RULES}")}, nil},
		{"no jetrules step", &ComputePipesConfig{ConditionalPipesConfig: []ConditionalPipeSpec{mapStep}}, nil},
		{"a variable the start does not have", &ComputePipesConfig{PipesConfig: rulesPipe("${LATER}")}, nil},
		{"a variable under an addl_env", &ComputePipesConfig{ConditionalPipesConfig: []ConditionalPipeSpec{
			{StepName: "rules", PipesConfig: rulesPipe("${NO_SUCH}"), AddlEnv: []ConditionalEnvVariable{{}}}}}, nil},

		{"a name of neither", &ComputePipesConfig{PipesConfig: rulesPipe("Map_Something")},
			[]string{`"a_process"`, "pipes_config, pipe 0, apply 0", `"Map_Something"`, "no rule sequence and no rule set"}},
		{"a rule file that is not a rule set", &ComputePipesConfig{PipesConfig: rulesPipe("jet_rules/c_main.jr")},
			[]string{`"jet_rules/c_main.jr"`}},
		{"a variable naming neither", &ComputePipesConfig{PipesConfig: rulesPipe("${NO_SUCH}")},
			[]string{`"${NO_SUCH}", which is "NO_SUCH_SEQ" in this run,`}},
		{"no process_name", &ComputePipesConfig{PipesConfig: rulesPipe("")},
			[]string{`"a_process"`, "no jetrules_config.process_name"}},
		{"on a later step", &ComputePipesConfig{ConditionalPipesConfig: []ConditionalPipeSpec{
			mapStep, {StepName: "rules", PipesConfig: rulesPipe("nope")}}},
			[]string{`conditional_pipes_config[1] (step_name "rules"), pipe 0, apply 0`, `"nope"`}},
		{"on a reducing step", &ComputePipesConfig{ReducingPipesConfig: [][]PipeSpec{rulesPipe("nope")}},
			[]string{"reducing_pipes_config[0], pipe 0, apply 0"}},
		{"in a conditional_config override", override(TransformationSpec{Type: "jetrules",
			JetrulesConfig: &JetrulesSpec{ProcessName: "nope"}}),
			[]string{`conditional_pipes_config[0] (step_name "later"), pipe 0, apply 0, conditional_config[0]`}},
		{"in a partial override", override(TransformationSpec{JetrulesConfig: &JetrulesSpec{ProcessName: "nope"}}),
			[]string{"conditional_config[0]", `"nope"`}},
		{"a partial override giving no name", override(TransformationSpec{JetrulesConfig: &JetrulesSpec{}}), nil},
	}
	for _, c := range cases {
		err := validateJetrulesProcessNames(c.doc, "a_process", env, load)
		switch {
		case c.refused == nil && err != nil:
			t.Errorf("%s: refused: %v", c.name, err)
		case c.refused != nil && err == nil:
			t.Errorf("%s: accepted", c.name)
		case c.refused != nil:
			for _, want := range c.refused {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s: refusal %q does not say %q", c.name, err, want)
				}
			}
		}
	}

	// The workspace control is read only when a name is checked, once per start.
	loads = 0
	_ = validateJetrulesProcessNames(&ComputePipesConfig{ConditionalPipesConfig: []ConditionalPipeSpec{mapStep}}, "p", env, load)
	if loads != 0 {
		t.Errorf("read the workspace control %d times for a document with no jetrules step", loads)
	}
	two := &ComputePipesConfig{ReducingPipesConfig: [][]PipeSpec{rulesPipe("A_SEQ"), rulesPipe("jet_rules/a_main.jr")}}
	if err := validateJetrulesProcessNames(two, "p", env, load); err != nil || loads != 1 {
		t.Errorf("two jetrules steps: %v, the workspace control read %d times, want once", err, loads)
	}

	// A workspace control the start cannot read refuses the start, as the nodes
	// would fail on it.
	err := validateJetrulesProcessNames(&ComputePipesConfig{PipesConfig: rulesPipe("A_SEQ")}, "a_process", env,
		func() (*rete.WorkspaceControl, error) { return nil, errors.New("no such file") })
	if err == nil || !strings.Contains(err.Error(), "no such file") || !strings.Contains(err.Error(), `"a_process"`) {
		t.Errorf("an unreadable workspace control: got %v", err)
	}
}

// The start reads the workspace control of the workspace it synced, at
// WORKSPACES_HOME/WORKSPACE, through GetWorkspaceControl, whose cache a sync
// clears (TestASyncClearsTheCachedWorkspaceControl).
func TestTheStartReadsTheWorkspaceControl(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "ws"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "ws", "workspace_control.json"),
		[]byte(`{"rule_sets": ["jet_rules/a_main.jr"], "rule_sequences": [{"name": "S", "rule_sets": ["jet_rules/a_main.jr"]}]}`),
		0o644); err != nil {
		t.Fatal(err)
	}
	savedHome, savedPrefix := workspaceHome, wsPrefix
	workspaceHome, wsPrefix = home, "ws"
	ClearJetrulesCaches()
	defer func() {
		workspaceHome, wsPrefix = savedHome, savedPrefix
		ClearJetrulesCaches()
	}()
	wc, err := GetWorkspaceControl()
	if err != nil {
		t.Fatal(err)
	}
	if len(wc.RuleFileNames("S")) != 1 || len(wc.RuleFileNames("jet_rules/a_main.jr")) != 1 {
		t.Errorf("read %+v", wc)
	}
}
