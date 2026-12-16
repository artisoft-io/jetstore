package compute_pipes

import (
	"fmt"
	"strings"

	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
	"github.com/artisoft-io/jetstore/jets/utils"
)

// validateJetrulesProcessNames refuses a jetrules step whose
// jetrules_config.process_name names neither a rule sequence nor a rule set of
// the workspace, so that the pipeline fails when its first step starts rather
// than on every node of the step that runs the rules.
//
// It resolves the name as the step does: the env variables substituted
// (NewJetrulesTransformationPipe, with the run's env), then looked up in the
// workspace control, a rule sequence by its name first and then a rule set by
// its main rule file (RuleFileNames, the lookup RunRuleSets makes). A name that
// resolves to no rule set there fails on the nodes with "no rulesets found".
//
// env is the env the start builds (prepareCpipesEnv), from which every step's
// starts. A name still holding a "$" once it is substituted names a variable
// the start does not have, which a step's addl_env or the run sets; and when
// the document has an addl_env, a name holding a "$" may take another value at
// the step than at the start. Both are left to the run, unchecked. Every other
// name is checked in every step and every conditional_config override, whatever
// its when (forEachTransformation): a name that resolves to nothing is wrong
// wherever it sits.
//
// loadControl reads the workspace control; it is called once, and only when a
// name is to be checked.
func validateJetrulesProcessNames(cpConfig *ComputePipesConfig, processName string, env map[string]any,
	loadControl func() (*rete.WorkspaceControl, error)) error {
	hasAddlEnv := false
	for i := range cpConfig.ConditionalPipesConfig {
		if len(cpConfig.ConditionalPipesConfig[i].AddlEnv) > 0 {
			hasAddlEnv = true
		}
	}
	var wc *rete.WorkspaceControl
	return forEachTransformation(cpConfig, func(site transformationSite, spec *TransformationSpec) error {
		// A conditional_config override with no type is merged into its host
		// (MergeTransformationSpec), its jetrules_config replacing the host's:
		// its name is checked when it gives one.
		partial := spec.Type == "" && site.override >= 0
		if spec.Type != "jetrules" && !(partial && spec.JetrulesConfig != nil) {
			return nil
		}
		value := ""
		if spec.JetrulesConfig != nil {
			value = spec.JetrulesConfig.ProcessName
		}
		if value == "" && partial {
			return nil
		}
		if value == "" {
			return fmt.Errorf("configuration error: process %q: %s is a jetrules step with no "+
				"jetrules_config.process_name; it must name a rule sequence or a rule set of the workspace "+
				"(workspace_control.json)", processName, site.where)
		}
		if hasAddlEnv && strings.Contains(value, "$") {
			return nil
		}
		resolved := utils.ReplaceEnvVars(value, env)
		if strings.Contains(resolved, "$") {
			return nil
		}
		if wc == nil {
			var err error
			if wc, err = loadControl(); err != nil {
				return fmt.Errorf("while reading the workspace control to check the jetrules steps of process %q: %v",
					processName, err)
			}
		}
		if len(wc.RuleFileNames(resolved)) > 0 {
			return nil
		}
		named := fmt.Sprintf("%q", value)
		if resolved != value {
			named = fmt.Sprintf("%q, which is %q in this run,", value, resolved)
		}
		return fmt.Errorf("configuration error: process %q: %s is a jetrules step whose jetrules_config.process_name "+
			"%s names no rule sequence and no rule set of the workspace (workspace_control.json); "+
			"the pipeline is not started", processName, site.where, named)
	})
}

// ValidateJetrulesProcessNames is validateJetrulesProcessNames for a caller
// outside the package that supplies its own workspace control: the compute pipes
// contract harness (tools/cpipes_contract/harness), which mirrors the checks a
// start makes on a document.
func ValidateJetrulesProcessNames(cpConfig *ComputePipesConfig, processName string, env map[string]any,
	loadControl func() (*rete.WorkspaceControl, error)) error {
	return validateJetrulesProcessNames(cpConfig, processName, env, loadControl)
}
