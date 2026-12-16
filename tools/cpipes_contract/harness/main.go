// The Go side of the validation harness: feed synthesized configs through the real
// ValidatePipeSpecConfig, exactly the way the startup actions do.
//
// The Python side (cpipes_contract/harness.py) synthesizes a minimal config per
// (go_struct, type_token) from the matrix and the required-field-removal mutants;
// this program is deliberately dumb — it holds no opinion about the matrix and
// only answers "does JetStore accept this document", so the contract under test
// is the one the engine actually enforces.
//
// Protocol: a JSON array of {"id", "config"} on stdin, a JSON array of results on
// stdout. Two failure stages are distinguished because they mean different things
// to the caller: "decode" is a document json.Unmarshal refuses (a wrong go_type in
// the matrix, or a synthesis bug), "validate" is a rejection by the config
// validator (the thing the harness exists to observe).
//
// Each step is validated on a fresh unmarshal of the document: the validator
// mutates its input as it applies defaults, and the real callers each
// see a fresh copy per lambda invocation, so validating step N on a document
// step N-1 already mutated would test a state that never occurs.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	cp "github.com/artisoft-io/jetstore/jets/compute_pipes"
	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
	"github.com/artisoft-io/jetstore/jets/utils"
)

type caseIn struct {
	ID     string          `json:"id"`
	Config json.RawMessage `json:"config"`
}

type caseOut struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Stage string `json:"stage"` // ok | decode | validate
	Steps int    `json:"steps"` // steps that were validated; 0 is a vacuous accept
	Error string `json:"error,omitempty"`
}

// The env the When expressions of conditional steps are evaluated against,
// mirroring what actions_start_sharding_cp.go:100 puts there. Values are the
// quiet single-shard case; a synthesized config that depends on them is testing
// the wrong thing.
func evalEnv() map[string]any {
	env := map[string]any{
		"multi_step_sharding":   0,
		"total_file_size_bytes": 1024,
		"total_file_size_gb":    float64(1024) / 1024 / 1024 / 1024,
		"nbr_partitions":        1,
	}
	env["$MULTI_STEP_SHARDING"] = env["multi_step_sharding"]
	env["${TOTAL_FILE_SIZE}"] = env["total_file_size_bytes"]
	env["${TOTAL_FILE_SIZE_GB}"] = env["total_file_size_gb"]
	env["$NBR_PARTITIONS"] = env["nbr_partitions"]
	return env
}

// validateStep runs one step the way the startup actions do: select the step's
// pipes, apply the conditional transformation specs, then validate. The panic
// guard is there because the harness feeds the validator shapes no authored
// config ever has, and a panic must come back as a rejection, not kill the run.
func validateStep(raw json.RawMessage, stepId int) (validated bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			validated, err = true, fmt.Errorf("panic: %v", r)
		}
	}()
	startup := &cp.CpipesStartup{EnvSettings: evalEnv()}
	if err := json.Unmarshal(raw, &startup.CpConfig); err != nil {
		return true, err
	}
	pipeConfig, _, err := startup.CpConfig.GetComputePipes(stepId, startup.EnvSettings)
	if err != nil {
		return true, err
	}
	if pipeConfig == nil {
		return false, nil
	}
	if err := cp.ApplyAllConditionalTransformationSpec(pipeConfig, startup.EnvSettings); err != nil {
		return true, err
	}
	// Mirror the startup sequence: the validator only ever sees resolved operators.
	if err := cp.ResolveInferBackend(pipeConfig, startup.EnvSettings); err != nil {
		return true, err
	}
	return true, startup.ValidatePipeSpecConfig(&startup.CpConfig, pipeConfig)
}

func runCase(c caseIn) caseOut {
	var probe cp.ComputePipesConfig
	if err := json.Unmarshal(c.Config, &probe); err != nil {
		return caseOut{ID: c.ID, Stage: "decode", Error: err.Error()}
	}
	// Both entries that decode an authored document refuse one without
	// cluster_config before any step is selected: the sharding start step
	// (loadStartConfig) and the coordinator (UnmarshalComputePipesConfig).
	// ValidatePipeSpecConfig does not check it, so apply the exported one here.
	doc := string(c.Config)
	if _, err := cp.UnmarshalComputePipesConfig(&doc); err != nil {
		return caseOut{ID: c.ID, Stage: "validate", Error: err.Error()}
	}
	// The start also refuses a jetrules step with no jetrules_config.process_name,
	// in any step or conditional_config override, before any step is selected
	// (validateJetrulesProcessNames, called last by the start). A name it gives is
	// looked up in the workspace control; the harness tests the document and not a
	// workspace, so it answers with a control that holds every name the document
	// gives, and only a missing name is refused.
	env := evalEnv()
	if err := cp.ValidateJetrulesProcessNames(&probe, "harness", env, func() (*rete.WorkspaceControl, error) {
		return rete.NewWorkspaceControl(namedRuleSets(c.Config, env), nil), nil
	}); err != nil {
		return caseOut{ID: c.ID, Stage: "validate", Error: err.Error()}
	}
	// Deliberately not mirrored: the start's refusal of a jetrules step that would
	// run on the cpipesSM state machine's node (validateNoRulesOnCpipesSM). It needs
	// process_config.state_machine_name, which a document alone does not carry, so
	// the harness accepts such a step and a matrix row must not cite that check as
	// evidence of what the harness observes.
	steps := 0
	for stepId := 0; stepId < probe.NbrComputePipes(); stepId++ {
		validated, err := validateStep(c.Config, stepId)
		if validated {
			steps++
		}
		if err != nil {
			return caseOut{ID: c.ID, Stage: "validate", Steps: steps, Error: err.Error()}
		}
	}
	return caseOut{ID: c.ID, OK: true, Stage: "ok", Steps: steps}
}

// namedRuleSets is every jetrules_config.process_name the document gives, as
// written and with env substituted, wherever it sits.
func namedRuleSets(raw json.RawMessage, env map[string]any) []string {
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	var names []string
	var walk func(v any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			if jr, ok := node["jetrules_config"].(map[string]any); ok {
				if name, ok := jr["process_name"].(string); ok && name != "" {
					names = append(names, name, utils.ReplaceEnvVars(name, env))
				}
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, child := range node {
				walk(child)
			}
		}
	}
	walk(doc)
	return names
}

func main() {
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	var cases []caseIn
	if err := json.Unmarshal(input, &cases); err != nil {
		fmt.Fprintf(os.Stderr, "harness: bad input: %v\n", err)
		os.Exit(2)
	}
	results := make([]caseOut, len(cases))
	for i, c := range cases {
		results[i] = runCase(c)
	}
	out, err := json.Marshal(results)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Stdout.Write(out)
}
